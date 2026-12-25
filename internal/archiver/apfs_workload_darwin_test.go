//go:build darwin

package archiver

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/restic/restic/internal/apfs"
	"github.com/restic/restic/internal/backend"
	"github.com/restic/restic/internal/backend/cache"
	"github.com/restic/restic/internal/backend/local"
	"github.com/restic/restic/internal/data"
	"github.com/restic/restic/internal/fs"
	"github.com/restic/restic/internal/fsevents"
    "github.com/restic/restic/internal/macos"
    "strings"
	"github.com/restic/restic/internal/repository"
	"github.com/restic/restic/internal/restic"
	"golang.org/x/sys/unix"
)

// These fixtures are opt-in. Each process owns its source, cache and local
// repository. The source is quiescent throughout each Snapshot call. The
// privileged CLI fixture separately exercises real mounted snapshots.
const workloadMiB = 1 << 20

type workloadBackend struct {
	backend.Backend
	uploads, uploaded, loads, loaded atomic.Int64
	root                             string
}

func (b *workloadBackend) Save(ctx context.Context, h backend.Handle, r backend.RewindReader) error {
	b.uploads.Add(1)
	b.uploaded.Add(r.Length())
	return b.Backend.Save(ctx, h, r)
}

type workloadBytes struct{ n *atomic.Int64 }

func (w workloadBytes) Write(b []byte) (int, error) { w.n.Add(int64(len(b))); return len(b), nil }

func (b *workloadBackend) Load(ctx context.Context, h backend.Handle, length int, off int64, fn func(io.Reader) error) error {
	b.loads.Add(1)
	return b.Backend.Load(ctx, h, length, off, func(r io.Reader) error { return fn(io.TeeReader(r, workloadBytes{&b.loaded})) })
}

func workloadOK(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func workloadRepo(t *testing.T) (*repository.Repository, *workloadBackend) {
	t.Helper()
	root := t.TempDir()
	l, err := local.Create(t.Context(), local.Config{Path: filepath.Join(root, "repo"), Connections: 2}, t.Logf)
	workloadOK(t, err)
	b := &workloadBackend{Backend: l, root: root}
	r, _ := repository.TestRepositoryWithBackend(t, b, 2, repository.Options{})
	t.Cleanup(func() { workloadOK(t, r.Close()) })
	return r, b
}

func workloadWrite(t *testing.T, path string, off int64, p []byte) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0600)
	workloadOK(t, err)
	_, err = f.WriteAt(p, off)
	workloadOK(t, err)
	workloadOK(t, f.Close())
}

// Darwin's fpunchhole_t has two uint32 fields and two off_t fields.
// Require the actual hole to appear, rather than simulating a zero write.
func workloadPunch(t *testing.T, path string, off, size int64) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	workloadOK(t, err)
	defer f.Close()
	workloadOK(t, f.Sync())
	req := struct {
		Flags, Reserved uint32
		Offset, Length  int64
	}{Offset: off, Length: size}
	_, _, errno := syscall.Syscall(syscall.SYS_FCNTL, f.Fd(), unix.F_PUNCHHOLE, uintptr(unsafe.Pointer(&req)))
	if errno != 0 {
		t.Fatal(errno)
	}
	workloadOK(t, f.Sync())
	m, err := apfs.QueryLogicalExtents(f)
	workloadOK(t, err)
	for _, e := range m.Extents {
		if e.IsHole && e.LogicalOffset <= off && e.LogicalOffset+e.Length >= off+size {
			return
		}
	}
	t.Fatalf("no APFS hole after punching %s at %d", path, off)
}

func workloadDevice(t *testing.T) uint64 {
	info, err := fs.NewLocal().Lstat("src")
	workloadOK(t, err)
	if info.DeviceID == 0 {
		t.Fatal("invalid fixture device")
	}
	return info.DeviceID
}

func workloadCPU(t *testing.T) int64 {
	var u syscall.Rusage
	workloadOK(t, syscall.Getrusage(syscall.RUSAGE_SELF, &u))
	return u.Utime.Nano() + u.Stime.Nano()
}

func workloadRun(t *testing.T, r *repository.Repository, b *workloadBackend, parent *data.Snapshot, opt Options, mode, phase string) (*data.Snapshot, *Summary) {
	t.Helper()
	return measuredRun(t,r,b,parent,opt,mode,phase,fs.NewLocal())
}

func measuredRun(t *testing.T, r *repository.Repository, b *workloadBackend, parent *data.Snapshot, opt Options, mode, phase string, source fs.FS) (*data.Snapshot, *Summary) {
	t.Helper()
	counted := &countingFS{FS: source}
	arch := New(r, counted, opt)
	if os.Getenv("NATIVE_PHASE") != "" { arch.SelectByName = matrixSelection(t) }
    if os.Getenv("STRATEGIES")=="filters" && os.Getenv("NATIVE_PHASE")!="" {
        root:=source.(matrixSource)
        arch.SelectByName=func(p string)bool{
            path,e:=root.MetadataPath(p)
            if e!=nil{return true}
            if macos.IsTimeMachineExcludedAt(p,path){return false}
            if !strings.Contains(mode,"combined"){path,e=root.MetadataPath(p)}
            return e!=nil||!macos.IsDatalessCloudPlaceholder(path)
        }
    }
	var reads atomic.Uint64
	arch.StartFile = func(string) { reads.Add(1) }
	b.uploads.Store(0)
	b.uploaded.Store(0)
	b.loads.Store(0)
	b.loaded.Store(0)
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	cpu := workloadCPU(t)
	start := time.Now()
	so:=SnapshotOptions{ParentSnapshot:parent,Time:time.Now()}
    if pinned,ok:=source.(interface{ValidateSource(context.Context)error});ok{so.ValidateSource=pinned.ValidateSource}
    snap, id, sum, err := arch.Snapshot(t.Context(), []string{"src"}, so)
	elapsed := time.Since(start)
	cpu = workloadCPU(t) - cpu
	runtime.ReadMemStats(&after)
	workloadOK(t, err)
	if id.IsNull() || snap == nil {
		t.Fatal("no snapshot published")
	}
	var hits, saved, refHits, refMisses uint64
	if c := opt.APFSCloneCache; c != nil {
		hits, saved = c.Hits, c.Saved
	}
	if c := opt.ReferenceCache; c != nil {
		refHits, refMisses = c.Stats()
	}
	var disk int64
	workloadOK(t, filepath.Walk(b.root, func(_ string, info os.FileInfo, err error) error {
		if err == nil && info.Mode().IsRegular() {
			disk += info.Sys().(*syscall.Stat_t).Blocks * 512
		}
		return err
	}))
	t.Logf("WORKLOAD mode=%s phase=%s ms=%.3f cpu_ms=%.3f allocated=%d opens=%d reads=%d logical=%d new_data=%d blobs=%d puts=%d sent=%d gets=%d received=%d clone_hits=%d clone_bytes=%d ref_hits=%d ref_misses=%d disk=%d", mode, phase, elapsed.Seconds()*1000, float64(cpu)/1e6, after.TotalAlloc-before.TotalAlloc, counted.opens.Load(), reads.Load(), sum.ProcessedBytes, sum.DataSizeInRepo, sum.DataBlobs, b.uploads.Load(), b.uploaded.Load(), b.loads.Load(), b.loaded.Load(), hits, saved, refHits, refMisses, disk)
	// Reload the published snapshot. Validation I/O is outside the measurement.
	published, err := data.LoadSnapshot(t.Context(), r, id)
	workloadOK(t, err)
	if parent != nil && (published.Parent == nil || *published.Parent != *parent.ID()) {
		t.Fatal("published with the wrong parent")
	}
	if *published.Tree != *snap.Tree {
		t.Fatal("published a different tree")
	}
	return published, sum
}

// Validate each stored ID against the corresponding range of independent
// source bytes. Different chunk boundaries across modes are legitimate.
func verifyWorkload(t *testing.T, r *repository.Repository, snap *data.Snapshot, sum *Summary) {
	t.Helper()
	nodes := map[string]*data.Node{}
	collectTreeFiles(t, r, *snap.Tree, "", nodes)
	buf := make([]byte, 8*workloadMiB)
	var total uint64
	var files uint
	err := filepath.Walk("src", func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		n := nodes["/"+path]
		if n == nil || n.Mode.Perm() != info.Mode().Perm() || !n.ModTime.Equal(info.ModTime()) {
			t.Fatalf("missing or stale metadata: %s", path)
		}
		delete(nodes, "/"+path)
		if info.IsDir() {
			if n.Type != data.NodeTypeDir {
				t.Fatal(path)
			}
			return nil
		}
		if info.Mode()&os.ModeSymlink != 0 {
			link, err := os.Readlink(path)
			if err != nil || n.Type != data.NodeTypeSymlink || n.LinkTarget != link {
				t.Fatalf("link mismatch %s", path)
			}
			return nil
		}
		if n.Type != data.NodeTypeFile || n.Size != uint64(info.Size()) {
			t.Fatalf("size/type mismatch %s", path)
		}
		st := info.Sys().(*syscall.Stat_t)
		if n.Links != uint64(st.Nlink) || (st.Nlink > 1 && n.Inode != st.Ino) {
			t.Fatalf("hard link identity mismatch %s", path)
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		var off uint64
		for _, id := range n.Content {
			length, ok := r.LookupPersistedBlobSize(restic.BlobHandle{Type: restic.DataBlob, ID: id})
			if !ok || length == 0 || length > uint(len(buf)) {
				t.Fatalf("invalid reference %s", path)
			}
			if _, err := io.ReadFull(f, buf[:length]); err != nil || restic.Hash(buf[:length]) != id {
				t.Fatalf("stale bytes %s offset=%d: %v", path, off, err)
			}
			off += uint64(length)
		}
		if off != n.Size {
			t.Fatalf("layout ends at %d in %s", off, path)
		}
		files++
		total += off
		return nil
	})
	workloadOK(t, err)
	if len(nodes) != 0 || total != sum.ProcessedBytes || files != sum.Files.New+sum.Files.Changed+sum.Files.Unchanged {
		t.Fatalf("unexpected paths=%d files=%d bytes=%d summary=%+v", len(nodes), files, total, sum)
	}
}

func mixedSource(t *testing.T) {
	for _, d := range []string{"clones", "sparse", "edits", "small", "links", "empty", "dense"} {
		workloadOK(t, os.MkdirAll("src/"+d, 0700))
	}
	rng := rand.New(rand.NewSource(20261221))
	block := make([]byte, 16*workloadMiB+37)
	_, err := rng.Read(block)
	workloadOK(t, err)
	workloadWrite(t, "src/clones/base", 0, block)
	for i := range 10 {
		workloadOK(t, unix.Clonefile("src/clones/base", fmt.Sprintf("src/clones/c%02d", i), 0))
	}
	for i := range 3 {
		_, err = rng.Read(block)
		workloadOK(t, err)
		workloadWrite(t, fmt.Sprintf("src/dense/d%d", i), 0, block)
	}
	for i := range 24 {
		d := fmt.Sprintf("src/small/%02d", i)
		workloadOK(t, os.Mkdir(d, 0700))
		for j := range 128 {
			k := i*128 + j
			workloadWrite(t, fmt.Sprintf("%s/f%03d", d, j), 0, block[k:k+k%4097])
		}
	}
	for i, size := range []int{0, 1, 4095, 4096, 4097, chunkReadBufSize - 1, chunkReadBufSize, chunkReadBufSize + 1, 8*workloadMiB - 1, 8 * workloadMiB, 8*workloadMiB + 1} {
		workloadWrite(t, fmt.Sprintf("src/edits/b%02d", i), 0, block[:size])
	}
	for _, name := range []string{"hole", "punch", "regrow", "fragment"} {
		p := "src/sparse/" + name
		workloadOK(t, os.WriteFile(p, nil, 0600))
		workloadOK(t, os.Truncate(p, 24*workloadMiB+17))
		if name == "hole" {
			continue
		}
		workloadWrite(t, p, 0, block[:workloadMiB])
		workloadWrite(t, p, 8*workloadMiB, block[:4*workloadMiB])
		workloadWrite(t, p, 24*workloadMiB+16, []byte("!"))
		if name == "fragment" {
			for i := range 128 {
				workloadWrite(t, p, int64(13*workloadMiB+i*65536), []byte{byte(i)})
			}
		}
	}
	workloadWrite(t, "src/links/target", 0, block[:8193])
	workloadOK(t, os.Link("src/links/target", "src/links/alias"))
	workloadOK(t, os.Symlink("target", "src/links/sym"))
	workloadOK(t, os.Symlink("missing", "src/links/dangling"))
}

func editWorkload(t *testing.T, phase string) []fsevents.DirtyEntry {
	var dirty []fsevents.DirtyEntry
	mark := func(p string, deep bool) {
		abs, err := filepath.Abs("src/" + p)
		workloadOK(t, err)
		dirty = append(dirty, fsevents.DirtyEntry{Path: abs, MustScanSubDirs: deep})
	}
	change := func(p string, pos int64) {
		path := "src/" + p
		st, err := os.Stat(path)
		workloadOK(t, err)
		f, err := os.Open(path)
		workloadOK(t, err)
		var b [1]byte
		_, err = f.ReadAt(b[:], pos)
		workloadOK(t, err)
		workloadOK(t, f.Close())
		b[0] ^= 0xff
		workloadWrite(t, path, pos, b[:])
		workloadOK(t, os.Chtimes(path, st.ModTime(), st.ModTime()))
		mark(p, false)
	}
	switch phase {
	case "byte":
		for i, off := range []int64{0, 4095, 4096, chunkReadBufSize - 1, chunkReadBufSize, 8 * workloadMiB, 16*workloadMiB + 36} {
			change(fmt.Sprintf("clones/c%02d", i), off)
		}
	case "append":
		for i, n := range []int{1, 4097, chunkReadBufSize + 1} {
			p := fmt.Sprintf("clones/c%02d", i+7)
			workloadWrite(t, "src/"+p, 16*workloadMiB+37, bytes.Repeat([]byte{byte(33 + i)}, n))
			mark(p, false)
		}
	case "holes":
		workloadPunch(t, "src/sparse/punch", 9*workloadMiB, 2*workloadMiB)
		workloadOK(t, os.Truncate("src/sparse/regrow", 8*workloadMiB+123))
		workloadOK(t, os.Truncate("src/sparse/regrow", 24*workloadMiB+17))
		workloadWrite(t, "src/sparse/hole", chunkReadBufSize-1, []byte{1, 2, 3})
		workloadWrite(t, "src/sparse/fragment", 13*workloadMiB+4095, bytes.Repeat([]byte{9}, 8194))
		mark("sparse", true)
	case "churn":
		change("links/alias", 4096)
		workloadOK(t, os.Remove("src/links/sym"))
		workloadOK(t, os.Symlink("../dense/d0", "src/links/sym"))
		workloadOK(t, os.Rename("src/small/01", "src/small/moved"))
		for i := range 128 {
			p := fmt.Sprintf("src/small/02/f%03d", i)
			workloadOK(t, os.Remove(p))
			if i%3 != 0 {
				workloadWrite(t, p, 0, []byte("replacement"))
			}
		}
		workloadOK(t, os.Remove("src/edits/b00"))
		workloadOK(t, os.Mkdir("src/edits/b00", 0700))
		workloadOK(t, os.Truncate("src/edits/b10", 0))
		workloadOK(t, os.Chmod("src/dense/d0", 0640))
		for _, d := range []string{"links", "small/01", "small/moved", "small/02", "edits", "dense"} {
			mark(d, true)
		}
	case "fragment":
		for i := range 64 {
			change("dense/d1", int64(i*241001))
		}
		workloadWrite(t, "src/dense/d2", 16*workloadMiB+37, []byte("append"))
		mark("dense/d2", false)
	}
	return dirty
}

func TestAPFSMixedWorkload(t *testing.T) {
	mode := os.Getenv("RESTIC_TEST_APFS_WORKLOAD")
	switch mode {
	case "read", "stat", "sparse", "clone", "events", "ordinary", "metadata", "cached":
	default:
		t.Skip("opt-in APFS matrix")
	}
	t.Chdir(t.TempDir())
	mixedSource(t)
	dev := workloadDevice(t)
	r, b := workloadRepo(t)
	base := filepath.Join(b.root, "cache")
	withCache := mode == "ordinary" || mode == "metadata" || mode == "cached"
	if withCache {
		c, err := cache.New(r.Config().ID.String(), base)
		workloadOK(t, err)
		r.UseCache(c, t.Logf)
	}
	if mode == "metadata" || mode == "cached" {
		workloadOK(t, r.EnableBackupTreeCache())
		defer r.CloseBackupTreeCache()
	}
	var parent *data.Snapshot
	for _, phase := range []string{"initial", "noop", "byte", "append", "holes", "churn", "fragment", "steady"} {
		dirty := editWorkload(t, phase)
		opts := Options{ForceReadFiles: mode == "read", APFSSparse: mode != "read" && mode != "stat"}
		if mode == "clone" || mode == "events" || withCache {
			opts.APFSCloneCache = apfs.NewCloneExtentCache()
			opts.APFSCloneCache.SnapshotDevice = dev
		}
		if parent != nil && (mode == "events" || withCache) {
			opts.FSEventsDirtyIndex = fsevents.NewDirtyPathIndex(dirty)
		}
		if mode == "cached" && parent != nil {
			c, err := OpenReferenceCache(base, r.Config(), r.Key(), r)
			workloadOK(t, err)
			if c == nil {
				t.Fatal("reference cache unavailable")
			}
			opts.ReferenceCache = c
		}
		s, sum := workloadRun(t, r, b, parent, opts, mode, phase)
		if opts.ReferenceCache != nil {
			workloadOK(t, opts.ReferenceCache.Close())
		}
		verifyWorkload(t, r, s, sum)
		if (phase == "noop" || phase == "steady") && sum.DataBlobs != 0 {
			t.Fatal("unchanged source added data")
		}
		if phase == "initial" && opts.APFSCloneCache != nil && opts.APFSCloneCache.Hits == 0 {
			t.Fatal("clone path never hit")
		}
		parent = s
	}
	repository.TestCheckRepo(t, r)
}

// Two TiB of logical VM images, never materialized or streamed as two
// TiB of zeros. Check every chunk position against an independent write
// ledger, including all zero chunks. A few MiB of real data cross 4 GiB,
// 16 GiB and EOF boundaries. Each tree holds one image.
func TestAPFSTwoTiB(t *testing.T) {
	if os.Getenv("RESTIC_TEST_APFS_WORKLOAD") != "large" {
		t.Skip("opt-in sparse scale test")
	}
	t.Chdir(t.TempDir())
	const size int64 = 32 << 30
	const images = 64
	type span struct {
		off  int64
		data []byte
	}
	ledger := map[string][]span{}
	add := func(p string, off int64, buf []byte) {
		workloadWrite(t, p, off, buf)
		ledger[p] = append(ledger[p], span{off, buf})
	}
	for i := range images {
		p := fmt.Sprintf("src/vm%02d/disk", i)
		workloadOK(t, os.MkdirAll(filepath.Dir(p), 0700))
		workloadOK(t, os.WriteFile(p, nil, 0600))
		workloadOK(t, os.Truncate(p, size))
		ledger[p] = nil
		if i == 0 {
			continue
		}
		add(p, 0, []byte{byte(i)})
		add(p, (4<<30)-1, []byte{byte(i), 12, 34})
		add(p, 16<<30, bytes.Repeat([]byte{byte(i)}, 128<<10))
		add(p, size-1, []byte{79})
	}
	dev := workloadDevice(t)
	r, b := workloadRepo(t)
	zero := restic.Hash(make([]byte, chunkReadBufSize))
	var parent *data.Snapshot
	base := filepath.Join(b.root, "cache")
	for _, phase := range []string{"initial", "rewrite", "noop", "populate", "validate", "warm"} {
		var dirty []fsevents.DirtyEntry
		for i := range images {
			p := fmt.Sprintf("src/vm%02d/disk", i)
			if phase == "rewrite" && i%8 == 1 {
				if i%16 == 1 {
					workloadPunch(t, p, 16<<30, 128<<10)
					ledger[p] = append(ledger[p][:2], ledger[p][3])
				} else {
					workloadOK(t, os.Truncate(p, 8<<30))
					workloadOK(t, os.Truncate(p, size))
					ledger[p] = ledger[p][:2]
				}
				add(p, (24<<30)+4095, []byte{0xad, 0xfe})
				abs, err := filepath.Abs(p)
				workloadOK(t, err)
				dirty = append(dirty, fsevents.DirtyEntry{Path: abs})
			}
			f, err := os.Open(p)
			workloadOK(t, err)
			em, err := apfs.QueryExtents(f)
			workloadOK(t, err)
			workloadOK(t, f.Close())
			if em.LogicalSize != size || em.AllocatedBytes > workloadMiB {
				t.Fatalf("unexpected real data in %s", p)
			}
		}
		opts := Options{APFSSparse: true, APFSCloneCache: apfs.NewCloneExtentCache()}
		opts.APFSCloneCache.SnapshotDevice = dev
		if parent != nil {
			opts.FSEventsDirtyIndex = fsevents.NewDirtyPathIndex(dirty)
		}
		if phase == "populate" {
			c, err := cache.New(r.Config().ID.String(), base)
			workloadOK(t, err)
			r.UseCache(c, t.Logf)
		}
		if phase == "populate" || phase == "validate" || phase == "warm" {
			workloadOK(t, r.EnableBackupTreeCache())
			checks, err := OpenReferenceCache(base, r.Config(), r.Key(), r)
			workloadOK(t, err)
			if checks == nil {
				t.Fatal("missing reference cache")
			}
			opts.ReferenceCache = checks
		}
		s, sum := workloadRun(t, r, b, parent, opts, "large", phase)
		if opts.ReferenceCache != nil {
			if hits, _ := opts.ReferenceCache.Stats(); phase == "warm" && hits == 0 {
				t.Fatal("did not exercise warm reference cache")
			}
			workloadOK(t, opts.ReferenceCache.Close())
			r.CloseBackupTreeCache()
		}
		if sum.ProcessedBytes != uint64(images*size) || sum.Files.New+sum.Files.Changed+sum.Files.Unchanged != images {
			t.Fatalf("incomplete workload: %+v", sum)
		}
		if phase != "initial" && phase != "rewrite" && sum.DataBlobs != 0 {
			t.Fatal("unchanged data uploaded")
		}
		nodes := map[string]*data.Node{}
		collectTreeFiles(t, r, *s.Tree, "", nodes)
		var refs, holes int64
		expected := make([]byte, chunkReadBufSize)
		for path, spans := range ledger {
			n := nodes["/"+path]
			if n == nil || n.Size != uint64(size) {
				t.Fatalf("wrong image %s", path)
			}
			var pos int64
			for _, id := range n.Content {
				refs++
				length := int64(chunkReadBufSize)
				if id != zero {
					l, ok := r.LookupPersistedBlobSize(restic.BlobHandle{Type: restic.DataBlob, ID: id})
					if !ok || l == 0 || l > chunkReadBufSize {
						t.Fatalf("unexpected blob length %d", l)
					}
					length = int64(l)
					clear(expected[:length])
				}
				for _, part := range spans {
					lo, hi := max(pos, part.off), min(pos+length, part.off+int64(len(part.data)))
					if hi <= lo {
						continue
					}
					if id == zero {
						t.Fatalf("lost written bytes in %s at %d", path, lo)
					}
					copy(expected[lo-pos:hi-pos], part.data[lo-part.off:hi-part.off])
				}
				if id == zero {
					holes += length
				} else if restic.Hash(expected[:length]) != id {
					t.Fatalf("stale or misplaced data %s at %d", path, pos)
				}
				pos += length
			}
			if pos != size {
				t.Fatalf("short image %s length=%d", path, pos)
			}
		}
		if n, ok := r.LookupPersistedBlobSize(restic.BlobHandle{Type: restic.DataBlob, ID: zero}); !ok || n != chunkReadBufSize || holes < images*size-(256<<20) {
			t.Fatal("missing sparse coverage")
		}
		t.Logf("SPARSE_ORACLE phase=%s images=%d logical=%d refs=%d zero_bytes=%d", phase, images, images*size, refs, holes)
		parent = s
	}
	repository.TestCheckRepo(t, r)
}
