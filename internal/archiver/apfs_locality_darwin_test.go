//go:build darwin

package archiver

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
	"time"

	"github.com/restic/restic/internal/apfs"
	"github.com/restic/restic/internal/backend/cache"
	"github.com/restic/restic/internal/data"
	"github.com/restic/restic/internal/fsevents"
	"github.com/restic/restic/internal/repository"
	"github.com/restic/restic/internal/restic"
)

// Keep file count and edit count fixed while varying the number of leaves
// touched. The precise and coarse inputs both cover every edit. Neither
// models the time required to acquire or certify the event history.
func TestAPFSLocality(t *testing.T) {
	if os.Getenv("RESTIC_TEST_APFS_WORKLOAD") != "locality" {
		t.Skip("opt-in APFS locality comparison")
	}
	round, err := strconv.Atoi(os.Getenv("RESTIC_LOCALITY_ROUND"))
	workloadOK(t, err)
	t.Chdir(t.TempDir())
	const leaves, width = 100, 100
	leaf := func(d int) string { return fmt.Sprintf("src/g%02d/project-%02d", d/10, d) }
	file := func(d, j int) string { return fmt.Sprintf("%s/item-%03d", leaf(d), j) }
	write := func(d, j int, version string) {
		id := restic.Hash([]byte(fmt.Sprintf("%s:%d:%d", version, d, j)))
		workloadOK(t, os.WriteFile(file(d, j), id[:], 0600))
	}
	for d := range leaves {
		workloadOK(t, os.MkdirAll(leaf(d), 0700))
		for j := range width {
			write(d, j, "initial")
		}
	}
	dev := workloadDevice(t)
	type trial struct {
		mode    string
		repo    *repository.Repository
		backend *workloadBackend
		parent  *data.Snapshot
		summary *Summary
		base    string
	}
	trials := []trial{{mode: "walk"}, {mode: "precise"}, {mode: "summaries"}, {mode: "coarse"}}
	for i := range trials {
		tr := &trials[i]
		tr.repo, tr.backend = workloadRepo(t)
		tr.base = filepath.Join(tr.backend.root, "cache")
		c, err := cache.New(tr.repo.Config().ID.String(), tr.base)
		workloadOK(t, err)
		tr.repo.UseCache(c, t.Logf)
	}
	states := []struct {
		phase        string
		dirs, perDir int
	}{
		{"initial", 0, 0}, {"fill", 0, 0}, {"validate", 0, 0}, {"warm", 0, 0},
		{"one", 1, 1}, {"ten-local", 1, 10}, {"ten-scattered", 10, 1},
		{"hundred-local", 1, 100}, {"hundred-scattered", 100, 1},
		{"thousand-local", 10, 100}, {"thousand-scattered", 100, 10},
		{"permissions", 100, 1}, {"false-positives", 100, 1},
		{"atomic", 10, 10}, {"half", 100, 50}, {"rewrite-all", 100, 100},
		{"swap-trees", 2, 0}, {"settled", 0, 0},
	}
	for step, state := range states {
		var precise, coarse []fsevents.DirtyEntry
		abs := func(p string) string {
			a, err := filepath.Abs(p)
			workloadOK(t, err)
			return a
		}
		for i := range state.dirs {
			d := i * (leaves / state.dirs)
			coarse = append(coarse, fsevents.DirtyEntry{Path: abs(leaf(d)), MustScanSubDirs: true})
			for j := range state.perDir {
				p := file(d, j)
				switch state.phase {
				case "permissions":
					workloadOK(t, os.Chmod(p, 0640))
				case "false-positives":
					// The file has reverted or an event was repeated. Do
					// not modify the source or report this as a data edit.
				case "atomic":
					st, err := os.Stat(p)
					workloadOK(t, err)
					id := restic.Hash([]byte("atomic:" + p))
					workloadOK(t, os.WriteFile(p+".tmp", id[:], st.Mode().Perm()))
					workloadOK(t, os.Chtimes(p+".tmp", st.ModTime(), st.ModTime()))
					workloadOK(t, os.Rename(p+".tmp", p))
					precise = append(precise, fsevents.DirtyEntry{Path: abs(p + ".tmp")})
				default:
					write(d, j, state.phase)
				}
				precise = append(precise, fsevents.DirtyEntry{Path: abs(p)})
			}
		}
		if state.phase == "swap-trees" {
			// Exchange two populated directories across parents. All old
			// paths still exist, pointing at different data.
			workloadOK(t, os.Rename(leaf(0), "holding"))
			workloadOK(t, os.Rename(leaf(50), leaf(0)))
			workloadOK(t, os.Rename("holding", leaf(50)))
			precise = coarse
		}
		var tree restic.ID
		// Rotate the first reader on every phase and repeat.
		for i := range trials {
			tr := &trials[(i+round+step)%len(trials)]
			opts := Options{APFSSparse: true, APFSCloneCache: apfs.NewCloneExtentCache()}
			opts.APFSCloneCache.SnapshotDevice = dev
			if tr.parent != nil && tr.mode != "walk" {
				paths := precise
				if tr.mode == "coarse" {
					paths = coarse
				}
				opts.FSEventsDirtyIndex = fsevents.NewDirtyPathIndex(paths)
			}
			if tr.mode == "summaries" || tr.mode == "coarse" {
				workloadOK(t, tr.repo.EnableBackupTreeCache())
				if tr.parent != nil {
					opts.ReferenceCache, err = OpenReferenceCache(tr.base, tr.repo.Config(), tr.repo.Key(), tr.repo)
					workloadOK(t, err)
					if opts.ReferenceCache == nil {
						t.Fatal("missing reference cache")
					}
				}
			}
			snap, sum := workloadRun(t, tr.repo, tr.backend, tr.parent, opts, tr.mode, state.phase)
			if opts.ReferenceCache != nil {
				workloadOK(t, opts.ReferenceCache.Close())
			}
			tr.repo.CloseBackupTreeCache()
			if i != 0 && tree != *snap.Tree {
				t.Fatalf("different published tree at %s mode %s, got %v expected %v", state.phase, tr.mode, snap.Tree, tree)
			}
			tree = *snap.Tree
			if sum.ProcessedBytes != leaves*width*32 || sum.Files.New+sum.Files.Changed+sum.Files.Unchanged != leaves*width {
				t.Fatalf("incomplete %s/%s: %+v", tr.mode, state.phase, sum)
			}
			if state.phase == "false-positives" && tree != *tr.parent.Tree {
				t.Fatal("unchanged source changed its tree")
			}
			tr.parent, tr.summary = snap, sum
		}
		// Exercise the same verification I/O on each repository so a
		// single mode does not get a privileged warm cache on the next pass.
		for _, tr := range trials {
			verifyWorkload(t, tr.repo, tr.parent, tr.summary)
		}
		if state.phase == "hundred-scattered" {
			probeEventPaths(t, round, file)
		}
		t.Logf("LOCALITY phase=%s files=10000 marked_dirs=%d precise=%d tree=%s", state.phase, len(coarse), len(precise), tree.String())
	}
	for _, tr := range trials {
		repository.TestCheckRepo(t, tr.repo)
	}
}

// Isolate the per-sibling check in arch.save. This fixture is frozen,
// contains only regular files below the leaves and has no alternate mounts.
// The parent-only probe is an experiment, never a source of backup decisions.
// It would be unsafe to assume these conditions on a mutable filesystem.
func probeEventPaths(t *testing.T, round int, file func(int, int) string) {
	const leaves, width = 100, 100
	workloadOK(t, os.Symlink("src", "alias"))
	for _, prefix := range []string{"src", "alias"} {
		var paths []string
		var changes []fsevents.DirtyEntry
		for d := range leaves {
			for j := range width {
				path, err := filepath.Abs(filepath.Join(prefix, file(d, j)[len("src/"):]))
				workloadOK(t, err)
				paths = append(paths, path)
				if j == 0 {
					real, err := filepath.EvalSymlinks(path)
					workloadOK(t, err)
					changes = append(changes, fsevents.DirtyEntry{Path: real})
				}
			}
		}
		idx := fsevents.NewDirtyPathIndex(changes)
		policies := []string{"per-file", "per-parent"}
		for order := range policies {
			policy := policies[(order+round)%len(policies)]
			var parent string
			runtime.GC()
			cpu := workloadCPU(t)
			start := time.Now()
			skipped := 0
			for i, p := range paths {
				var clean bool
				if policy == "per-file" {
					clean = shouldSkipDirCanonical(idx, p)
				} else {
					if i%width == 0 {
						var err error
						parent, err = filepath.EvalSymlinks(filepath.Dir(p))
						workloadOK(t, err)
					}
					clean = idx.ShouldSkipDir(p) && idx.ShouldSkipDir(filepath.Join(parent, filepath.Base(p)))
				}
				if clean != (i%width != 0) {
					t.Fatalf("%s %s wrong decision for %s", prefix, policy, p)
				}
				if clean {
					skipped++
				}
			}
			wall := time.Since(start)
			cpu = workloadCPU(t) - cpu
			t.Logf("PATH_PROBE root=%s policy=%s paths=%d skipped=%d wall_ms=%.3f cpu_ms=%.3f", prefix, policy, len(paths), skipped, wall.Seconds()*1000, float64(cpu)/1e6)
		}
	}
}
