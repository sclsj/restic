//go:build (darwin || linux) && (amd64 || arm64)

package archiver

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/restic/restic/internal/data"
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
	var seen uint
	start = time.Now()
	for i := range groups {
		p := groupPath(i)
		s, ok := j.directories.reusable(t.Context(), idx, p, p, uint64(i+1))
		if !ok || s.Tree != restic.Hash([]byte(p)) || s.Files != dirs*files || s.Dirs != dirs || s.Bytes != dirs*files*4096 {
			t.Fatalf("group %d invalid", i)
		}
		seen += s.Files
	}
	verify := time.Since(start)
	if seen != count {
		t.Fatal(seen)
	}
	verified := heap()
	runtime.KeepAlive(idx)
	t.Logf("RESULT files=%d groups=%d refs=%d disk_MiB=%.2f write=%s reopen=%s verify=%s index_baseline_heap_MiB=%.2f open_heap_delta_MiB=%.2f verified_heap_delta_MiB=%.2f", seen, groups, count+groups*(dirs+1), float64(size)/mib, write, reopen, verify, baseline, opened-baseline, verified-baseline)
}
