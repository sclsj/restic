package fsevents

import (
	"context"
	"testing"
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
