//go:build darwin && arm64 && cgo && mapcoverage

package archiver

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/restic/restic/internal/apfs"
	"github.com/restic/restic/internal/data"
	"github.com/restic/restic/internal/fs"
	"github.com/restic/restic/internal/fsevents"
)

func TestMultiWriterScale(t *testing.T) {
	nativeCIOnly(t)
	ctx := t.Context()
	phase := os.Getenv("NATIVE_PHASE")
	n, err := strconv.Atoi(phase)
	workloadOK(t, err)
	count, err := strconv.Atoi(os.Getenv("WORKERS"))
	workloadOK(t, err)
	mount := func(label string) *apfs.SnapshotHandle {
		name, id := os.Getenv(label+"_NAME"), os.Getenv(label+"_UUID")
		if name == "" || id == "" {
			t.Fatal("unidentified snapshot")
		}
		h, e := apfs.CreateOrResumeSnapshot(ctx, apfs.SnapshotConfig{ExistingName: name, ExistingUUID: id, PreserveExistingMount: true})
		workloadOK(t, e)
		t.Cleanup(func() { workloadOK(t, h.Cleanup()) })
		return h
	}
	a, b := mount("OLD"), mount("NEW")
	fsevents.ProbeAnchor, err = strconv.ParseUint(os.Getenv("MARKER"), 10, 64)
	workloadOK(t, err)
	index, events, ms := replayMatched(t, ctx)
	fmt.Printf("REPLAY phase=%s ms=%.3f events=%d accepted=%t\n", phase, ms, index.EntryCount(), index != nil)
	var fds, maps, partial []uint64
	var writerPaths []fsevents.DirtyEntry
	workloadOK(t, json.Unmarshal([]byte(os.Getenv("FD_IDS")), &fds))
	workloadOK(t, json.Unmarshal([]byte(os.Getenv("MAP_IDS")), &maps))
	build := func(label string, ids []uint64) Options {
		if index == nil {
			return Options{ForceReadFiles: true}
		}
		start := time.Now()
		slices.Sort(ids)
		ids = slices.Compact(ids)
		extra, e := apfs.ProbeResolve(ctx, b, ids)
		workloadOK(t, e)
		if label == "writers" {
			writerPaths = extra
		}
		idx := fsevents.NewDirtyPathIndex(append(slices.Clone(events), extra...))
		fmt.Printf("PLAN phase=%s mode=%s ids=%d paths=%d resolve_index_ms=%.3f\n", phase, label, len(ids), len(extra), float64(time.Since(start))/1e6)
		return Options{FSEventsDirtyIndex: idx}
	}
	all := build("writers", append(slices.Clone(fds), maps...))
	fd := build("fd", slices.Clone(fds))
	workloadOK(t, json.Unmarshal([]byte(os.Getenv("PARTIAL_IDS")), &partial))
	// The deliberately unsafe control omits a worker in both samples. A known incomplete inventory must not be used to authorize pruning.
	dropped := build("unsafe-drop", partial)
	opts := Options{FSEventsDirtyIndex: index, ForceReadFiles: index == nil}
	ax, err := apfs.NativeXID(ctx, a)
	workloadOK(t, err)
	bx, err := apfs.NativeXID(ctx, b)
	workloadOK(t, err)
	startNative := time.Now()
	plan, err := apfs.CompareNative(ctx, a, b, ax, bx, false)
	workloadOK(t, err)
	fmt.Printf("MODE native_ms=%.3f unresolved=%d walk=%t\n", float64(time.Since(startNative))/1e6, plan.Stats.Unresolved, plan.WalkIDs != nil)
	nativeOption := func(writers, replay bool) Options {
		var o Options
		var paths []fsevents.DirtyEntry
		if plan.WalkIDs != nil {
			o.NativeWalkIDs = make(map[uint64]struct{})
			for id := range plan.WalkIDs {
				o.NativeWalkIDs[id] = struct{}{}
			}
			if writers {
				for _, id := range append(slices.Clone(fds), maps...) {
					o.NativeWalkIDs[id] = struct{}{}
				}
			}
		} else {
			paths = slices.Clone(plan.Entries)
			if writers {
				paths = append(paths, writerPaths...)
			}
		}
		if replay {
			paths = append(paths, events...)
		}
		if plan.WalkIDs == nil || replay {
			o.FSEventsDirtyIndex = fsevents.NewDirtyPathIndex(paths)
		}
		return o
	}
	// Start from an independent frozen full backup. The fast paths above have
	// no access to the fixture's expected writes or its directory structure.
	swept := probeGenerationSweep(t, b, plan)
	repo, base := workloadRepo(t)
	parent, _ := measuredRun(t, repo, base, nil, Options{APFSSparse: true, ForceReadFiles: true}, "seed", phase, apfs.NewSnapshotFS(fs.NewLocal(), a))
	var reference *data.Snapshot
	var equal bool
	var combined, census *data.Snapshot
	var pairedRoots []*data.Snapshot
	for _, trial := range []struct {
		name string
		o    Options
	}{{"writers", all}, {"fd", fd}, {"unsafe-drop", dropped}, {"native-sweep", swept}, {"walk", Options{}}, {"walk-live", Options{}}, {"walk-paired", Options{}}, {"walk-paired-repeat", Options{}}, {"walk-repeat", Options{}}, {"replay", opts}, {"native", nativeOption(false, false)}, {"native-writers", nativeOption(true, false)}, {"native-writers-events", nativeOption(true, true)}, {"forced", Options{ForceReadFiles: true}}} {
		r, store := growthFork(t, base)
		var finish func(string)
		switch trial.name {
		case "walk-live", "walk-paired", "walk-paired-repeat":
			trial.o, finish = probeInlineGuard(t, b, trial.name != "walk-live")
		}
		trial.o.APFSSparse = true
		snap, sum := measuredRun(t, r, store, parent, trial.o, trial.name, phase, apfs.NewSnapshotFS(fs.NewLocal(), b))
		if finish != nil {
			finish(trial.name)
		}
		if trial.name == "walk-paired" || trial.name == "walk-paired-repeat" {
			pairedRoots = append(pairedRoots, snap)
		}
		if int(sum.Files.New+sum.Files.Changed+sum.Files.Unchanged) != n+count*8 {
			t.Fatal("wrong file count")
		}
		if trial.name == "writers" {
			reference = snap
		}
		if trial.name == "native-sweep" {
			census = snap
		}
		if trial.name == "native-writers-events" {
			combined = snap
		}
		misses := map[string]int{}
		for i := 0; i < count; i++ {
			for _, name := range []string{"open", "mapped", "alias", "closed", "gap", "quiet", "protected", "reader"} {
				path := fmt.Sprintf("src/writer-%02d/%s/data", i, name)
				abs, e := filepath.Abs(path)
				workloadOK(t, e)
				want, e := os.ReadFile(b.ResolveSnapshotPath(abs))
				workloadOK(t, e)
				if len(want) != 4096 || want[0] != map[string]byte{"open": 'B', "mapped": 'M', "alias": 'M', "closed": 'C', "gap": 'G', "quiet": 'A', "protected": 'P', "reader": 'R'}[name] {
					t.Fatalf("unexpected frozen bytes %s", path)
				}
				got := readArchivedFileBytes(t, ctx, r, *snap.Tree, "/"+path)
				if !bytes.Equal(want, got) {
					misses[name]++
				}
			}
		}
		fmt.Printf("CHECK phase=%s mode=%s misses=%v tree=%s\n", phase, trial.name, misses, snap.Tree.String())
		if trial.name == "forced" {
			if len(misses) != 0 {
				t.Fatal("invalid reread oracle")
			}
			equal = *reference.Tree == *snap.Tree
			fmt.Printf("MODE paired_tree_equal=%t\n", len(pairedRoots) == 2 && *pairedRoots[0].Tree == *snap.Tree && *pairedRoots[1].Tree == *snap.Tree)
			fmt.Printf("MODE sweep_tree_equal=%t\n", *census.Tree == *snap.Tree)
			fmt.Printf("MODE combined_tree_equal=%t\n", *combined.Tree == *snap.Tree)
		}
	}
	fmt.Printf("ORACLE phase=%s guarded_tree_equal=%t accepted_replay=%t\n", phase, equal, index != nil)
	if !equal || index == nil {
		t.Fatal("writer coverage did not pass")
	}
}
