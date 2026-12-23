//go:build darwin && arm64 && cgo && mapcoverage

package archiver

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/restic/restic/internal/apfs"
	"github.com/restic/restic/internal/data"
	"github.com/restic/restic/internal/fs"
	"github.com/restic/restic/internal/fsevents"
	"github.com/restic/restic/internal/repository"
)

type mapEndpoint struct {
	Inode             uint64
	Size              int64
	Modified, Changed int64
	Generation        uint32
	Clone             uint64
	ValidPhysical     bool
	Layout            []apfs.Extent
	Hash              [32]byte
}

// Read only the frozen view. Extent positions are measured as an extra
// invalidation signal. Matching physical positions never certify content.
func readMapEndpoint(t *testing.T, h *apfs.SnapshotHandle, p string) mapEndpoint {
	t.Helper()
	name := h.ResolveSnapshotPath(p)
	s, err := os.Lstat(name)
	workloadOK(t, err)
	st := s.Sys().(*syscall.Stat_t)
	if !s.Mode().IsRegular() || uint64(st.Dev) != h.DeviceID() {
		t.Fatal("unexpected source")
	}
	e := mapEndpoint{Inode: st.Ino, Size: s.Size(), Modified: s.ModTime().UnixNano(), Changed: st.Ctimespec.Nano(), Generation: apfs.ProbeGen(name), Clone: apfs.ProbeClone(name)}
	f, err := os.Open(name)
	workloadOK(t, err)
	em, err := apfs.QueryExtents(f)
	workloadOK(t, f.Close())
	if err == nil && em != nil {
		e.ValidPhysical = true
		e.Layout = em.Extents
		for _, x := range e.Layout {
			if !x.IsHole && x.PhysicalOffset <= 0 {
				e.ValidPhysical = false
			}
		}
	}
	raw, err := os.ReadFile(name)
	workloadOK(t, err)
	e.Hash = sha256.Sum256(raw)
	return e
}

func replayMatched(t *testing.T, ctx context.Context) (*fsevents.DirtyPathIndex, []fsevents.DirtyEntry, float64) {
	t.Helper()
	id, err := strconv.ParseUint(os.Getenv("BASELINE"), 10, 64)
	workloadOK(t, err)
	volume := apfs.DefaultDataVolume
	uuid, err := fsevents.GetVolumeUUID(volume)
	workloadOK(t, err)
	start := time.Now()
	resp, err := fsevents.ReplayDataVolume(ctx, []string{volume}, id, uuid)
	if err != nil || resp == nil || resp.FullScanRequired || !resp.HistoryDone {
		fmt.Printf("REJECTED replay %v\n", err)
		return nil, nil, float64(time.Since(start)) / 1e6
	}
	idx := fsevents.NewDirtyPathIndex(resp.DirtyPaths)
	return idx, resp.DirtyPaths, float64(time.Since(start)) / 1e6
}

func TestMapCoverage(t *testing.T) {
	nativeCIOnly(t)
	ctx := t.Context()
	phase := os.Getenv("NATIVE_PHASE")
	root, err := filepath.Abs("src")
	workloadOK(t, err)
	var mapped []string
	var live map[string]uint32
	workloadOK(t, json.Unmarshal([]byte(os.Getenv("MAPPED")), &mapped))
	workloadOK(t, json.Unmarshal([]byte(os.Getenv("LIVEGEN")), &live))
	mount := func(label string) *apfs.SnapshotHandle {
		name, id := os.Getenv(label+"_NAME"), os.Getenv(label+"_UUID")
		if name == "" || id == "" {
			t.Fatal("missing immutable endpoint")
		}
		h, e := apfs.CreateOrResumeSnapshot(ctx, apfs.SnapshotConfig{ExistingName: name, ExistingUUID: id, PreserveExistingMount: true})
		workloadOK(t, e)
		t.Cleanup(func() { workloadOK(t, h.Cleanup()) })
		return h
	}
	old, cur := mount("OLD"), mount("NEW")
	a, err := apfs.NativeXID(ctx, old)
	workloadOK(t, err)
	b, err := apfs.NativeXID(ctx, cur)
	workloadOK(t, err)
	fsevents.ProbeAnchor, err = strconv.ParseUint(os.Getenv("MARKER"), 10, 64)
	workloadOK(t, err)
	eventIndex, events, eventMS := replayMatched(t, ctx)
	// Construct independent replay-based plans before native comparison and
	// before any inventory of source names, generations or payloads.
	writerOption := func(withMaps bool) Options {
		if eventIndex == nil {
			return Options{ForceReadFiles: true}
		}
		var descriptors, regions []uint64
		workloadOK(t, json.Unmarshal([]byte(os.Getenv("FD_IDS")), &descriptors))
		workloadOK(t, json.Unmarshal([]byte(os.Getenv("MAP_IDS")), &regions))
		if withMaps {
			descriptors = append(descriptors, regions...)
		}
		slices.Sort(descriptors)
		ids := slices.Compact(descriptors)
		started := time.Now()
		apfs.ProbeMissing = nil
		apfs.ProbeAllowWalk = true
		extra, e := apfs.ProbeResolve(ctx, cur, ids)
		workloadOK(t, e)
		idx := fsevents.NewDirtyPathIndex(append(slices.Clone(events), extra...))
		fmt.Printf("WRITER_PLAN phase=%s maps=%t ids=%d names=%d resolve_index_ms=%.3f\n", phase, withMaps, len(ids), len(extra), float64(time.Since(started))/1e6)
		opts := Options{FSEventsDirtyIndex: idx}
		if len(apfs.ProbeMissing) > 0 {
			opts.NativeWalkIDs = make(map[uint64]struct{})
			for _, id := range ids {
				opts.NativeWalkIDs[id] = struct{}{}
			}
		}
		fmt.Printf("MODE phase=%s maps=%t missing=%d walk=%t\n", phase, withMaps, len(apfs.ProbeMissing), opts.NativeWalkIDs != nil)
		return opts
	}
	fdOnly, allWriters := writerOption(false), writerOption(true)
	postIndex := fsevents.NewDirtyPathIndex(fsevents.ProbeEvents)
	start := time.Now()
	plan, err := apfs.CompareNative(ctx, old, cur, a, b, false)
	workloadOK(t, err)
	native := Options{NativeWalkIDs: plan.WalkIDs}
	if plan.WalkIDs == nil {
		native.FSEventsDirtyIndex = fsevents.NewDirtyPathIndex(plan.Entries)
	}
	nativeMS := float64(time.Since(start)) / 1e6
	fmt.Printf("TIMES %s replay_ms=%.3f native_ms=%.3f unresolved=%d events=%d\n", phase, eventMS, nativeMS, plan.Stats.Unresolved, eventIndex.EntryCount())
	if phase == "current" {
		cost, e := filepath.Abs("cost")
		workloadOK(t, e)
		out, e := exec.CommandContext(ctx, filepath.Join(os.Getenv("RUNNER_TEMP"), "guard-cost"), "cost", cost, old.ResolveSnapshotPath(cost), cur.ResolveSnapshotPath(cost)).CombinedOutput()
		fmt.Print(string(out))
		workloadOK(t, e)
	}
	var names []string
	frozen := cur.ResolveSnapshotPath(root)
	workloadOK(t, filepath.WalkDir(frozen, func(p string, d os.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if d.Type().IsRegular() {
			rel, e := filepath.Rel(frozen, p)
			if e != nil {
				return e
			}
			names = append(names, rel)
		}
		return nil
	}))
	var extra []fsevents.DirtyEntry
	liveAdds, extentAdds, hybridAdds := make(map[string]uint64), make(map[string]uint64), make(map[string]uint64)
	sampledIDs := make(map[uint64]struct{})
	expected := map[string][32]byte{}
	for _, name := range names {
		abs := filepath.Join(root, name)
		x, y := readMapEndpoint(t, old, abs), readMapEndpoint(t, cur, abs)
		expected[name] = y.Hash
		marked := slices.Contains(mapped, name)
		if marked {
			sampledIDs[y.Inode] = struct{}{}
			extra = append(extra, fsevents.DirtyEntry{Path: abs})
		}
		px := "unknown"
		if x.ValidPhysical && y.ValidPhysical {
			px = strconv.FormatBool(!slices.Equal(x.Layout, y.Layout))
		}
		// These controls use only positive invalidations. Hashes are reserved for the oracle.
		if live[name] == 0 || y.Generation == 0 || live[name] != y.Generation {
			liveAdds[abs] = y.Inode
		}
		if px != "false" {
			extentAdds[abs] = y.Inode
		}
		if marked || eventIndex == nil || !eventIndex.ShouldSkipDir(abs) {
			hybridAdds[abs] = y.Inode
		}
		fmt.Printf("OBS %s %s bytes=%t stat=%t gen=%d,%d live=%d clone=%d,%d ext=%s native=%t replay=%t after_marker=%t mapped=%t inode=%t mtime=%t ctime=%t size=%t\n", phase, name, x.Hash != y.Hash, x.Modified != y.Modified || x.Changed != y.Changed || x.Size != y.Size || x.Inode != y.Inode, x.Generation, y.Generation, live[name], x.Clone, y.Clone, px, apfs.ProbeIDs[y.Inode], eventIndex != nil && !eventIndex.ShouldSkipDir(abs), !postIndex.ShouldSkipDir(abs), marked, x.Inode != y.Inode, x.Modified != y.Modified, x.Changed != y.Changed, x.Size != y.Size)
	}
	augmented := Options{}
	if plan.WalkIDs != nil {
		for i := range plan.WalkIDs {
			sampledIDs[i] = struct{}{}
		}
		augmented.NativeWalkIDs = sampledIDs
	} else {
		augmented.FSEventsDirtyIndex = fsevents.NewDirtyPathIndex(append(slices.Clone(plan.Entries), extra...))
	}
	// In the fixture we can enumerate all files. Production would pay for this work.
	merged := func(invalid map[string]uint64) Options {
		if plan.WalkIDs != nil {
			ids := make(map[uint64]struct{})
			for id := range plan.WalkIDs {
				ids[id] = struct{}{}
			}
			for _, id := range invalid {
				ids[id] = struct{}{}
			}
			return Options{NativeWalkIDs: ids}
		}
		entries := slices.Clone(plan.Entries)
		for p := range invalid {
			entries = append(entries, fsevents.DirtyEntry{Path: p})
		}
		return Options{FSEventsDirtyIndex: fsevents.NewDirtyPathIndex(entries)}
	}
	repo, base := workloadRepo(t)
	parent, _ := measuredRun(t, repo, base, nil, Options{ForceReadFiles: true, APFSSparse: true}, "seed", phase, apfs.NewSnapshotFS(fs.NewLocal(), old))
	var full *data.Snapshot
	for _, trial := range []struct {
		name string
		opts Options
	}{
		{"forced", Options{ForceReadFiles: true}}, {"native", native}, {"replay", Options{FSEventsDirtyIndex: eventIndex, ForceReadFiles: eventIndex == nil}}, {"after-marker", Options{FSEventsDirtyIndex: postIndex}}, {"mapped-native", augmented}, {"walk", Options{}},
		{"fd-replay", fdOnly}, {"writers-replay", allWriters}, {"live-gen-native", merged(liveAdds)}, {"extent-native", merged(extentAdds)}, {"maps-events-native", merged(hybridAdds)},
	} {
		r, storage := growthFork(t, base)
		trial.opts.APFSSparse = true
		snap, _ := measuredRun(t, r, storage, parent, trial.opts, trial.name, phase, apfs.NewSnapshotFS(fs.NewLocal(), cur))
		if trial.name == "forced" {
			full = snap
		}
		var bad []string
		for _, n := range names {
			if sha256.Sum256(readArchivedFileBytes(t, ctx, r, *snap.Tree, "/src/"+n)) != expected[n] {
				bad = append(bad, n)
			}
		}
		fmt.Printf("RESULT %s %s mismatches=%d names=%s tree_equal=%t\n", phase, trial.name, len(bad), strings.Join(bad, ","), *full.Tree == *snap.Tree)
		if trial.name == "forced" && len(bad) > 0 {
			t.Fatal("invalid forced control")
		}
		if trial.name == "mapped-native" {
			repository.TestCheckRepo(t, r)
		}
	}
}
