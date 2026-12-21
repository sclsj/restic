//go:build (darwin || linux) && (amd64 || arm64)

package archiver

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/restic/restic/internal/backend/cache"
	"github.com/restic/restic/internal/data"
	"github.com/restic/restic/internal/repository"
	"github.com/restic/restic/internal/repository/crypto"
	"github.com/restic/restic/internal/repository/index"
	"github.com/restic/restic/internal/repository/pack"
	"github.com/restic/restic/internal/restic"
)

// Exercise the actual journal, transaction, summary and validation paths
// without creating millions of filesystem entries or contacting a backend.
type scaleLoader struct{ restic.Loader }

func (scaleLoader) LookupBlobSize(restic.BlobHandle) (uint, bool) { return 4096, true }

type scaleIndex struct{ *index.Index }

func (s scaleIndex) LookupPersistedBlobSize(h restic.BlobHandle) (uint, bool) { return s.LookupSize(h) }

func TestDirectoryCheckpointNineMillion(t *testing.T) {
	if os.Getenv("RESTIC_TEST_CHECKPOINT_SCALE") != "9000000" {
		t.Skip("large synthetic workload")
	}
	const groups, dirs, files = 4500, 250, 8
	const count = groups * dirs * files
	const mib = 1 << 20
	heap := func() float64 {
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return float64(m.HeapAlloc) / mib
	}
	path := filepath.Join(t.TempDir(), "scale.wal")
	key := crypto.NewRandomKey()
	h := ResumeHeader{RepoID: "scale", Selection: "fixture", VolumePath: "/src"}
	open := func(resume bool) *ResumeJournal {
		op := OpenResumeJournal
		if resume {
			op = OpenExistingResumeJournal
		}
		j, ok, err := op(path, h)
		if err != nil || ok != resume {
			t.Fatalf("open %v: %v %v", resume, ok, err)
		}
		if !resume {
			if err = j.SetAPFSSnapshotIdentity("fixture", testSnapshotUUID); err != nil {
				t.Fatal(err)
			}
		}
		if err = j.BindSnapshot("fixture", testSnapshotUUID, 42); err != nil {
			t.Fatal(err)
		}
		if err = j.EnableDirectoryCheckpoints(key, resume); err != nil {
			t.Fatal(err)
		}
		return j
	}
	// One unique 4 KiB blob per file, one tree per directory. Build a real
	// in-memory index independently so its heap isn't charged to checkpoints.
	idx := scaleIndex{index.NewIndex()}
	idx.Preallocate(restic.DataBlob, count)
	idx.Preallocate(restic.TreeBlob, groups*(dirs+1))
	groupPath := func(i int) string { return fmt.Sprintf("/src/group-%05d", i) }
	walk := func(j *ResumeJournal) {
		for g := range groups {
			base := groupPath(g)
			rootID := restic.Hash([]byte(base))
			var root directoryBuilder
			if j != nil {
				root = directoryBuilder{d: j.directories, path: base, source: base, inode: uint64(g + 1), repo: scaleLoader{}}
			}
			var blobs pack.Blobs
			add := func(id restic.ID, kind restic.BlobType) {
				blobs = append(blobs, pack.Blob{BlobHandle: restic.BlobHandle{Type: kind, ID: id}, UncompressedLength: 4096, Length: 2048})
			}
			for k := range dirs {
				name := fmt.Sprintf("d%03d", k)
				dir := base + "/" + name
				tree := restic.Hash([]byte(dir))
				var b directoryBuilder
				if j != nil {
					b = directoryBuilder{d: j.directories, path: dir, source: dir, inode: uint64(k + 1), repo: scaleLoader{}}
				}
				for f := range files {
					p := dir + "/file-" + string(rune('a'+f))
					id := restic.Hash([]byte(p))
					if j == nil {
						add(id, restic.DataBlob)
						continue
					}
					n := &data.Node{Name: filepath.Base(p), Type: data.NodeTypeFile, Size: 4096, Links: 1, Content: restic.IDs{id}}
					if err := j.RecordCompletedFile(p, p, 42, n); err != nil {
						t.Fatal(err)
					}
					if !b.add(p, n) {
						t.Fatal("record file")
					}
				}
				if j == nil {
					add(tree, restic.TreeBlob)
					continue
				}
				if err := b.finish(tree, 4096); err != nil {
					t.Fatal(err)
				}
				if !root.add(dir, &data.Node{Type: data.NodeTypeDir, Name: name, Inode: uint64(k + 1), Subtree: &tree}) {
					t.Fatal("record child")
				}
			}
			if j == nil {
				add(rootID, restic.TreeBlob)
				idx.StorePack(rootID, blobs)
				continue
			}
			if err := root.finish(rootID, 4096); err != nil {
				t.Fatal(err)
			}
			if g%1000 == 999 {
				t.Logf("checkpointed %d files", (g+1)*dirs*files)
			}
		}
	}
	walk(nil)
	idx.Finalize()
	baseline := heap()
	start := time.Now()
	j := open(false)
	walk(j)
	dbPath := j.directories.path
	if err := j.FlushAndKeep(); err != nil {
		t.Fatal(err)
	}
	write := time.Since(start)
	var size int64
	for _, p := range []string{path, dbPath} {
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		size += fi.Size()
	}
	start = time.Now()
	j = open(true)
	reopen := time.Since(start)
	defer j.CloseAndRemove()
	if j.FileCount() != 0 {
		t.Fatal("unexpected legacy replay")
	}
	opened := heap()
	loader := &scaleSummaryIndex{persisted: idx, epoch: new(index.ValidationEpoch)}
	// Model an immutable manifest while using the same actual index for
	// every reference lookup. No repository files are created for this index.
	for g := range groups {
		loader.ids = append(loader.ids, restic.Hash([]byte(groupPath(g))))
	}
	const refs = count + groups*(dirs+1)
	verifyAll := func(checks *ReferenceCache, wantCalls int) time.Duration {
		t.Helper()
		loader.calls = 0
		var seen uint
		start := time.Now()
		for i := range groups {
			p := groupPath(i)
			s, ok := j.directories.reusableWithCache(t.Context(), loader, p, p, uint64(i+1), checks)
			if !ok || s.Tree != restic.Hash([]byte(p)) || s.Files != dirs*files || s.Dirs != dirs || s.Bytes != dirs*files*4096 {
				t.Fatalf("group %d invalid", i)
			}
			seen += s.Files
		}
		if seen != count || loader.calls != wantCalls {
			t.Fatalf("files=%d lookups=%d expected=%d", seen, loader.calls, wantCalls)
		}
		return time.Since(start)
	}
	verify := verifyAll(nil, refs)
	verified := heap()
	t.Logf("RESULT files=%d groups=%d refs=%d disk_MiB=%.2f write=%s reopen=%s verify=%s index_baseline_heap_MiB=%.2f open_heap_delta_MiB=%.2f verified_heap_delta_MiB=%.2f", count, groups, refs, float64(size)/mib, write, reopen, verify, baseline, opened-baseline, verified-baseline)
	base := t.TempDir()
	cfg := restic.Config{ID: restic.NewRandomID(), Version: 2}
	openChecks := func() *ReferenceCache {
		c, err := OpenReferenceCache(base, cfg, key, loader)
		if err != nil || c == nil {
			t.Fatalf("reference cache: %v", err)
		}
		return c
	}
	start = time.Now()
	checks := openChecks()
	verifyAll(checks, refs)
	if err := checks.Close(); err != nil {
		t.Fatal(err)
	}
	cold := time.Since(start)
	st, err := os.Stat(filepath.Join(base, cfg.ID.String(), referenceCacheName))
	if err != nil {
		t.Fatal(err)
	}
	loader.epoch = new(index.ValidationEpoch)
	start = time.Now()
	checks = openChecks()
	defer checks.Close()
	verifyAll(checks, 0)
	warm := time.Since(start)
	if hits, misses := checks.Stats(); hits != groups || misses != 0 {
		t.Fatalf("hits=%d misses=%d", hits, misses)
	}
	retained := heap()
	t.Logf("REFERENCE_CACHE files=%d groups=%d refs=%d plain=%s cold=%s warm=%s warm_lookups=%d bytes=%d heap_delta_MiB=%.2f", count, groups, refs, verify, cold, warm, loader.calls, st.Size(), retained-verified)
	runtime.KeepAlive(idx)

	// Exercise the production encrypted metadata cache separately, after
	// timing recovery. Validate every hit against the same full-size index.
	r, backend := repository.TestRepositoryWithBackend(t, nil, 2, repository.Options{})
	dir := t.TempDir()
	enable := func(r *repository.Repository) {
		local, err := cache.New(r.Config().ID.String(), dir)
		if err != nil {
			t.Fatal(err)
		}
		r.UseCache(local, t.Logf)
		if err := r.EnableBackupTreeCache(); err != nil {
			t.Fatal(err)
		}
	}
	enable(r)
	start = time.Now()
	for i := range groups {
		p := groupPath(i)
		s, ok := j.directories.summaryFor(p, p, uint64(i+1))
		if !ok {
			t.Fatal("missing checkpoint group")
		}
		r.StoreBackupSubtreeSummary(s.Tree, s.encode())
	}
	r.CloseBackupTreeCache()
	fill := time.Since(start)
	fi, err := os.Stat(filepath.Join(dir, r.Config().ID.String(), "backup-metadata-v2"))
	if err != nil || fi.Size() > 512*mib {
		t.Fatalf("cache size: %v %v", fi, err)
	}
	r = repository.TestOpenBackend(t, backend)
	start = time.Now()
	enable(r)
	defer r.CloseBackupTreeCache()
	cacheOpen := time.Since(start)
	loader.calls = 0
	start = time.Now()
	hits := 0
	for i := range groups {
		id := restic.Hash([]byte(groupPath(i)))
		raw := r.LoadBackupSubtreeSummary(id)
		if raw == nil {
			continue
		}
		var s subtreeSummary
		if !s.decode(raw) || !s.valid(t.Context(), loader, id) || s.Files != dirs*files || s.Dirs != dirs {
			t.Fatalf("invalid cached group %d", i)
		}
		hits++
	}
	if hits < groups*99/100 {
		t.Fatalf("low hit count %d/%d", hits, groups)
	}
	t.Logf("METADATA_CACHE files=%d groups=%d hits=%d cached_files=%d logical_MiB=%.2f fill=%s reopen=%s verify_hits=%s", count, groups, hits, hits*dirs*files, float64(fi.Size())/mib, fill, cacheOpen, time.Since(start))
	loader.calls = 0
	start = time.Now()
	for i := range groups {
		id := restic.Hash([]byte(groupPath(i)))
		raw := r.LoadBackupSubtreeSummary(id)
		if raw == nil {
			continue
		}
		var s subtreeSummary
		if !s.loadCached(t.Context(), loader, id, raw, checks) || s.Files != dirs*files || s.Dirs != dirs {
			t.Fatalf("invalid warm group %d", i)
		}
	}
	if total, misses := checks.Stats(); total != uint64(groups+hits) || misses != 0 || loader.calls != 0 {
		t.Fatalf("warm metadata hits=%d misses=%d lookups=%d", total, misses, loader.calls)
	}
	t.Logf("REFERENCE_METADATA files=%d groups=%d hits=%d warm=%s lookups=%d", count, groups, hits, time.Since(start), loader.calls)

}

type scaleSummaryIndex struct {
	restic.Loader
	persisted scaleIndex
	epoch     *index.ValidationEpoch
	ids       restic.IDs
	calls     int
}

func (s *scaleSummaryIndex) PersistedValidationState() (*index.ValidationEpoch, restic.IDs) {
	return s.epoch, s.ids
}

func (s *scaleSummaryIndex) LookupPersistedBlobSize(h restic.BlobHandle) (uint, bool) {
	s.calls++
	return s.persisted.LookupPersistedBlobSize(h)
}

func (s scaleSummaryIndex) LookupBlobSize(h restic.BlobHandle) (uint, bool) {
	return s.persisted.LookupPersistedBlobSize(h)
}

// Compare retained marker decisions for the same 1,125,000 parent paths.
// No source files or markers are created by this test.
func TestSnapshotMarkerNineMillion(t *testing.T) {
	if os.Getenv("RESTIC_TEST_CHECKPOINT_SCALE") != "9000000" {
		t.Skip("large synthetic workload")
	}
	const groups, dirs, files = 4500, 250, 8
	heap := func() int64 {
		runtime.GC()
		var mem runtime.MemStats
		runtime.ReadMemStats(&mem)
		return int64(mem.HeapAlloc)
	}
	run := func(immutable bool) (float64, int) {
		baseline := heap()
		rc := newRejectionCache()
		rc.immutable = immutable
		peak := 0
		for g := range groups {
			for d := range dirs {
				p := fmt.Sprintf("/System/Volumes/Data/Users/test/Library/Containers/group-%05d/subdir-%03d", g, d)
				for f := range files {
					v, ok := rc.Get(p)
					if !ok {
						if f != 0 {
							t.Fatal("lost decision between sibling files")
						}
						rc.Store(p, d%100 == 0)
					} else if v != (d%100 == 0) {
						t.Fatal("incorrect cached decision")
					}
				}
				peak = max(peak, len(rc.m))
			}
		}
		delta := heap() - baseline
		runtime.KeepAlive(rc)
		return float64(delta) / (1 << 20), peak
	}
	before, oldPeak := run(false)
	after, peak := run(true)
	if oldPeak != groups*dirs || peak > maxSnapshotMarkerDirs {
		t.Fatalf("peak live=%d snapshot=%d", oldPeak, peak)
	}
	t.Logf("MARKER_CACHE files=%d dirs=%d unbounded_heap_MiB=%.2f bounded_heap_MiB=%.2f peak_entries=%d", groups*dirs*files, groups*dirs, before, after, peak)
}
