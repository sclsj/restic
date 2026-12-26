package fsevents

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"
)

func TestDeviceHistoryCoverage(t *testing.T) {
	root := mountCoverage{apfsDataVolumePrefix, true}
	for _, mounts := range [][]mountCoverage{{}, {{"/", false}}, {root, {"relative", false}}, {root, {apfsDataVolumePrefix, false}}, {root, {"/system/Volumes/data", false}}} {
		if _, err := newDataCoverage(mounts); err == nil {
			t.Fatalf("accepted ambiguous mounts %v", mounts)
		}
	}
	c, err := newDataCoverage([]mountCoverage{root, {"/", false}, {"/Volumes/current", false}})
	if err != nil {
		t.Fatal(err)
	}
	req := ResolveRequest{Targets: []string{apfsDataVolumePrefix}, HasParentSnapshot: true, ParentSnapshotID: "P", Selection: "S", SnapshotSource: true, SourceBoundary: 20, SourceVolumeUUID: "V"}
	prev := DataBaseline{Cursor: CursorState{BaselineVersion: BaselineVersion, EventID: 10, SnapshotID: "P", Selection: "S", VolumeUUID: "V"}, Recheck: map[string]bool{"/Volumes/removed": true, "/Users/u/cloud": false, "/Users/u/old-cache": true}}
	deps := ResolverDeps{
		QueryDaemon: func(context.Context, uint64, string) (*IPCResponse, error) {
			t.Fatal("device cursor sent to host daemon")
			return nil, nil
		},
		GetCurrentEventID: func() uint64 { return 30 }, GetVolumeUUID: func(string) (string, error) { return "V", nil },
		ReplayFromDisk: func(_ context.Context, paths []string, id uint64, volume string) (*IPCResponse, error) {
			if len(paths) != 1 || paths[0] != apfsDataVolumePrefix || id != 10 || volume != "V" {
				t.Fatal("wrong event domain")
			}
			return &IPCResponse{HistoryDone: true, CurrentEventID: 30, VolumeUUID: "V", DirtyPaths: []DirtyEntry{{Path: apfsDataVolumePrefix + "/Users/u/cache/Cachedir.Tag"}, {Path: "/Users/u/tm-dir", Flags: flagItemIsDirBit}, {Path: "/Users/u/cloud2/item"}}}, nil
		},
	}
	resolve := func() ResolveResult { return c.resolve(context.Background(), req, prev, true, deps) }
	p := resolve()
	if p.Mode != ModeDiskHistory || p.UsedDaemon || p.DirtyIndex == nil {
		t.Fatalf("no device reuse: %+v", p)
	}
	for _, path := range []string{"/Volumes/current/file", "/Volumes/removed/file", "/Users/u/old-cache/deep", "/Users/u/cache/child", "/Users/u/tm-dir/sub", "/Users/u/cloud", "/Users/u/cloud2/item"} {
		for _, prefix := range []string{"", apfsDataVolumePrefix} {
			if p.DirtyIndex.ShouldSkipDir(prefix + path) {
				t.Errorf("missed %s%s", prefix, path)
			}
		}
	}
	if !p.DirtyIndex.ShouldSkipDir(apfsDataVolumePrefix + "/Users/u/clean") {
		t.Fatal("unrelated sibling rescanned")
	}
	req.AllowMetadataUpgrade = true
	prev.Cursor.BaselineVersion = 5
	upgrade := resolve()
	if upgrade.Mode != ModeParentScan || upgrade.DirtyIndex != nil || upgrade.ParentInvalidations == nil {
		t.Fatalf("expected upgrade walk: %+v", upgrade)
	}
	for _, path := range []string{"/Volumes/current/file", "/Volumes/removed/file", "/Users/u/old-cache/deep", "/Users/u/cache/child", "/Users/u/cloud2/item"} {
		if upgrade.ParentInvalidations.ShouldSkipDir(path) {
			t.Errorf("upgrade missed %s", path)
		}
	}
	prev.Recheck["relative"] = true
	if invalid := resolve(); invalid.Mode != ModeFullScanFallback || invalid.ParentInvalidations != nil {
		t.Fatalf("invalid upgrade dependency: %+v", invalid)
	}
	delete(prev.Recheck, "relative")
	prev.Cursor.BaselineVersion = BaselineVersion
	req.AllowMetadataUpgrade = false
	c.RecheckParent(apfsDataVolumePrefix + "/.fseventsd")
	c.RecheckParent(apfsDataVolumePrefix + "/Users/u/cloud/x")
	c.RecheckCache(apfsDataVolumePrefix + "/Users/u/cache")
	b, err := c.Baseline(CursorState{Mode: string(p.Mode)}, prev)
	if err != nil || b.Increments != 1 || len(b.Recheck) != 3 || !b.Recheck[apfsDataVolumePrefix+"/Users/u/cache"] {
		t.Fatalf("unexpected dependencies %+v %v", b, err)
	}
	fallback := func() {
		t.Helper()
		p := resolve()
		if p.DirtyIndex != nil || p.Mode != ModeFullScanFallback {
			t.Fatal("authorized unsafe reuse")
		}
	}
	prev.Increments = maxIncrements
	fallback()
	prev.Increments = 0
	req.SourceBoundary = 9
	fallback()
	req.SourceBoundary = 20
	req.SourceVolumeUUID = "other"
	fallback()
	req.SourceVolumeUUID = "V"
	req.ParentSnapshotID = "other"
	fallback()
	req.ParentSnapshotID = "P"
	req.Selection = "changed"
	fallback()
	req.Selection = "S"
	prev.Recheck["relative"] = true
	fallback()
	prev.Recheck = nil
	fallback()
	c.RecheckParent("relative/path")
	if _, err := c.Baseline(CursorState{}, prev); err == nil {
		t.Fatal("invalid dependency persisted")
	}
}

// Use the checkpoint workload's geometry. Measure only event planning and
// source traversal decisions. No source files, tree lookups or cloud I/O.
func TestDataHistoryNineMillion(t *testing.T) {
	if os.Getenv("RESTIC_TEST_CHECKPOINT_SCALE") != "9000000" {
		t.Skip("large synthetic workload")
	}
	const groups, dirs, files = 4500, 250, 8
	const root = apfsDataVolumePrefix
	c, err := newDataCoverage([]mountCoverage{{root, true}, {"/", false}, {"/Volumes/Other", false}})
	if err != nil {
		t.Fatal(err)
	}
	req := ResolveRequest{Targets: []string{root}, Selection: "S", HasParentSnapshot: true, ParentSnapshotID: "parent", SnapshotSource: true, SourceBoundary: 20, SourceVolumeUUID: "V"}
	prev := DataBaseline{Cursor: CursorState{BaselineVersion: BaselineVersion, EventID: 10, SnapshotID: "parent", Selection: "S", VolumeUUID: "V"}, Recheck: map[string]bool{}}
	base := func(g int) string { return fmt.Sprintf("/Users/test/group-%05d", g) }
	var events []DirtyEntry
	// A changed file in every tenth group, a new cache in every twentieth,
	// and a previously excluded placeholder in a different set of groups.
	for g := 0; g < groups; g += 10 {
		events = append(events, DirtyEntry{Path: root + base(g) + "/d000/file-a"})
		if g%20 == 0 {
			events = append(events, DirtyEntry{Path: base(g) + "/d001/CACHEDIR.TAG"})
		}
		prev.Recheck[root+base(g+1)+"/d002"] = false
	}
	deps := ResolverDeps{
		GetCurrentEventID: func() uint64 { return 30 },
		GetVolumeUUID:     func(string) (string, error) { return "V", nil },
		ReplayFromDisk: func(context.Context, []string, uint64, string) (*IPCResponse, error) {
			return &IPCResponse{HistoryDone: true, CurrentEventID: 30, VolumeUUID: "V", DirtyPaths: events}, nil
		},
	}
	start := time.Now()
	plan := c.resolve(context.Background(), req, prev, true, deps)
	build := time.Since(start)
	if plan.DirtyIndex == nil {
		t.Fatal(plan.Reason)
	}
	start = time.Now()
	visited := 0
	for g := range groups {
		group := root + base(g)
		if plan.DirtyIndex.ShouldSkipDir(group) {
			if g%10 < 2 {
				t.Fatalf("skipped dirty group %d", g)
			}
			continue
		}
		for d := range dirs {
			dirty := !plan.DirtyIndex.ShouldSkipDir(fmt.Sprintf("%s/d%03d", group, d))
			want := (g%10 == 0 && d == 0) || (g%20 == 0 && d == 1) || (g%10 == 1 && d == 2)
			if dirty != want {
				t.Fatalf("group %d dir %d dirty=%t", g, d, dirty)
			}
			if dirty {
				visited += files
			}
		}
	}
	if visited != 9000 {
		t.Fatal(visited)
	}
	t.Logf("DEVICE_PLAN files=%d events=%d excluded_parents=%d revisit_file_slots=%d eligible_to_skip=%d build=%s decide=%s", groups*dirs*files, len(events), len(prev.Recheck), visited, groups*dirs*files-visited, build, time.Since(start))
}
