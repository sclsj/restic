//go:build darwin

package archiver

import (
	"fmt"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/restic/restic/internal/apfs"
	"github.com/restic/restic/internal/backend/local"
	"github.com/restic/restic/internal/data"
	"github.com/restic/restic/internal/repository"
	"github.com/restic/restic/internal/restic"
	"golang.org/x/sys/unix"
)

// Only same-inode growth at a final size above 256 MiB. Counts, aggregate
// endpoint lengths and maximum final lengths are measured. The per-file
// split, contents, sparse layout and locations of edits are synthetic.
type growthBin struct {
	name                   string
	count                  int64
	before, after, largest int64
}

type growthFile struct {
	path          string
	before, after int64
	inode         uint64
}

func (b growthBin) files(t *testing.T) []growthFile {
	remaining, delta := b.after, b.after-b.before
	var files []growthFile
	for i := range b.count {
		n := b.count - i
		size := remaining / n
		if i == 0 {
			size = b.largest
		}
		add := delta / n
		if size <= 256*workloadMiB || size > b.largest || (size > 1<<30) != (b.largest > 1<<30) || add <= 0 || size <= add {
			t.Fatal("growth histogram cannot be reproduced")
		}
		files = append(files, growthFile{path: fmt.Sprintf("src/%s-%02d", b.name, i), before: size - add, after: size})
		remaining -= size
		delta -= add
	}
	if remaining != 0 || delta != 0 {
		t.Fatal("unbalanced growth histogram")
	}
	return files
}

// Clone each immutable baseline object on the same APFS volume. A second
// incremental must not find chunks uploaded by the first incremental.
func growthFork(t *testing.T, base *workloadBackend) (*repository.Repository, *workloadBackend) {
	t.Helper()
	root := t.TempDir()
	src, dst := filepath.Join(base.root, "repo"), filepath.Join(root, "repo")
	workloadOK(t, filepath.WalkDir(src, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if entry.IsDir() {
			return os.Mkdir(target, 0700)
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("unexpected repository object %s", rel)
		}
		return unix.Clonefile(path, target, 0)
	}))
	be, err := local.Open(t.Context(), local.Config{Path: dst, Connections: 2}, t.Logf)
	workloadOK(t, err)
	b := &workloadBackend{Backend: be, root: root}
	r := repository.TestOpenBackend(t, b)
	t.Cleanup(func() { workloadOK(t, r.Close()) })
	workloadOK(t, r.LoadIndex(t.Context(), restic.NoopTerminalCounterFactory))
	return r, b
}

func TestAPFSGrowth(t *testing.T) {
	if os.Getenv("RESTIC_TEST_APFS_WORKLOAD") != "growth" {
		t.Skip("opt-in APFS growth profiles")
	}
	for _, profile := range []struct {
		name   string
		sparse bool
		bins   []growthBin
	}{
		{"short", false, []growthBin{
			{"mid", 2, 1_449_084_259, 1_449_136_083, 1_055_924_224},
		}},
		{"long", true, []growthBin{
			{"mid", 6, 2_557_871_148, 2_645_225_694, 674_516_992},
			{"large", 4, 36_978_475_008, 37_704_577_024, 23_863_230_464},
		}},
	} {
		t.Run(profile.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			workloadOK(t, os.Mkdir("src", 0700))
			mode := "growth-" + profile.name
			dev := workloadDevice(t)
			opts := func() Options {
				c := apfs.NewCloneExtentCache()
				c.SnapshotDevice = dev
				return Options{APFSSparse: true, APFSCloneCache: c}
			}
			rng := rand.New(rand.NewSource(211))
			buf := make([]byte, workloadMiB)
			write := func(path string, offset, length int64) {
				f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0600)
				workloadOK(t, err)
				_, err = f.Seek(offset, io.SeekStart)
				workloadOK(t, err)
				n, err := io.CopyBuffer(f, io.LimitReader(rng, length), buf)
				workloadOK(t, err)
				if n != length {
					t.Fatal("short fixture write")
				}
				workloadOK(t, f.Close())
			}
			var files []growthFile
			for _, bin := range profile.bins {
				files = append(files, bin.files(t)...)
			}
			for i := range files {
				f := &files[i]
				if profile.sparse {
					// Dense stripes at the beginning, middle and EOF keep
					// real payload I/O bounded on a hosted Mac.
					for _, off := range []int64{0, f.before / 2, f.before - 4*workloadMiB} {
						write(f.path, off, 4*workloadMiB)
					}
				} else {
					write(f.path, 0, f.before)
				}
				info, err := os.Stat(f.path)
				workloadOK(t, err)
				f.inode = info.Sys().(*syscall.Stat_t).Ino
			}
			// The independent source reader checks every published reference,
			// including logical zeros. It runs outside the archive timer.
			initialIDs := make(map[restic.ID]bool)
			check := func(r *repository.Repository, snap *data.Snapshot, sum *Summary, phase string) {
				verifyWorkload(t, r, snap, sum)
				nodes := make(map[string]*data.Node)
				collectTreeFiles(t, r, *snap.Tree, "", nodes)
				start := 0
				for _, bin := range profile.bins {
					var allocated, total, refs, unmatched int64
					for _, file := range files[start : start+int(bin.count)] {
						f, err := os.Open(file.path)
						workloadOK(t, err)
						em, err := apfs.QueryLogicalExtents(f)
						workloadOK(t, err)
						workloadOK(t, f.Close())
						want := file.after
						if phase == "initial" {
							want = file.before
						}
						if em.Inode != file.inode || em.LogicalSize != want || (em.HoleBytes != 0) != profile.sparse {
							t.Fatalf("unexpected source layout for %s: %+v", file.path, em)
						}
						total += em.LogicalSize
						allocated += em.AllocatedBytes
						for _, id := range nodes["/"+file.path].Content {
							refs++
							if phase == "initial" {
								initialIDs[id] = true
							} else if !initialIDs[id] {
								unmatched++
							}
						}
					}
					start += int(bin.count)
					t.Logf("GROWTH_ORACLE mode=%s phase=%s bin=%s files=%d before=%d after=%d growth=%d logical=%d data_extents_bytes=%d refs=%d refs_absent_from_initial=%d",
						mode, phase, bin.name, bin.count, bin.before, bin.after, bin.after-bin.before, total, allocated, refs, unmatched)
				}
			}

			r, b := workloadRepo(t)
			parent, sum := workloadRun(t, r, b, nil, opts(), mode, "initial")
			check(r, parent, sum, "initial")
			for _, f := range files {
				if profile.sparse {
					// Write across the old EOF, leave a hole, then fill the
					// final stripe. The measured data says nothing about holes.
					write(f.path, f.before, 1*workloadMiB)
					write(f.path, f.after-11*workloadMiB, 11*workloadMiB)
				} else {
					write(f.path, f.before, f.after-f.before)
				}
			}
			for _, phase := range []string{"extend", "rewrite-grow"} {
				if phase == "rewrite-grow" {
					// Same EOF and suffix as extend. Mutate old logical bytes
					// as a guard against assuming all growth is append-only.
					for _, f := range files {
						write(f.path, 4095, 2)
						write(f.path, f.before/2+1, 4096)
						write(f.path, f.before-1, 1)
					}
				}
				repo, backend := growthFork(t, b)
				snap, sum := workloadRun(t, repo, backend, parent, opts(), mode, phase)
				check(repo, snap, sum, phase)
				if sum.Files.Changed != uint(len(files)) || sum.DataBlobs == 0 {
					t.Fatalf("growth was missed: %+v", sum)
				}
				warm, stats := workloadRun(t, repo, backend, snap, opts(), mode, phase+"-warm")
				if *warm.Tree != *snap.Tree || stats.DataBlobs != 0 || stats.Files.Unchanged != uint(len(files)) {
					t.Fatalf("unchanged pass after %s: %+v", phase, stats)
				}
				repository.TestCheckRepo(t, repo)
			}
		})
	}
}
