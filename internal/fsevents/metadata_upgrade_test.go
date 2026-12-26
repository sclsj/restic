package fsevents

import (
	"context"
	"testing"
)

func TestMetadataUpgrade(t *testing.T) {
	req := ResolveRequest{
		Targets: []string{"/src"}, Selection: "S", ParentSnapshotID: "P", HasParentSnapshot: true,
		AllowMetadataUpgrade: true, SnapshotSource: true, SourceBoundary: 20, SourceVolumeUUID: "V",
		SavedCursor: CursorState{BaselineVersion: 5, Selection: "S", SnapshotID: "P", VolumeUUID: "V", EventID: 10},
	}
	response := IPCResponse{CurrentEventID: 30, VolumeUUID: "V", HistoryDone: true, WatchPaths: req.Targets, DirtyPaths: []DirtyEntry{{Path: "/src/changed"}}}
	deps := ResolverDeps{
		GetCurrentEventID: func() uint64 { return 30 },
		GetVolumeUUID:     func(string) (string, error) { return "V", nil },
		QueryDaemon:       func(context.Context, uint64, string) (*IPCResponse, error) { return &response, nil },
	}
	resolve := func(r ResolveRequest) ResolveResult { return ResolveIncrementalPlan(context.Background(), r, deps) }
	p := resolve(req)
	if p.Mode != ModeParentScan || p.DirtyIndex != nil || p.ParentInvalidations == nil || p.ShouldCommitID != 0 || p.ParentInvalidations.ShouldSkipDir("/src/changed") || !p.ParentInvalidations.ShouldSkipDir("/src/quiet") {
		t.Fatalf("unsafe upgrade: %+v", p)
	}
	ClampCursorForAPFSSnapshot(&p, 0, true)
	if p.Mode != ModeFullScanFallback || p.ParentInvalidations != nil || p.NextCursor != 0 {
		t.Fatalf("unknown boundary: %+v", p)
	}
	for name, change := range map[string]func(*ResolveRequest){
		"older":           func(r *ResolveRequest) { r.SavedCursor.BaselineVersion = 4 },
		"future":          func(r *ResolveRequest) { r.SavedCursor.BaselineVersion = BaselineVersion + 1 },
		"not eligible":    func(r *ResolveRequest) { r.AllowMetadataUpgrade = false },
		"live":            func(r *ResolveRequest) { r.SnapshotSource = false },
		"forced":          func(r *ResolveRequest) { r.ForceFullScan = true },
		"other parent":    func(r *ResolveRequest) { r.ParentSnapshotID = "other" },
		"other selection": func(r *ResolveRequest) { r.Selection = "other" },
		"other volume":    func(r *ResolveRequest) { r.SourceVolumeUUID = "other" },
		"obsolete source": func(r *ResolveRequest) { r.SourceBoundary = 9 },
		"incomplete":      func(r *ResolveRequest) { r.SavedCursor.Incomplete = true },
	} {
		r := req
		change(&r)
		if got := resolve(r); got.Mode != ModeFullScanFallback || got.DirtyIndex != nil || got.ParentInvalidations != nil {
			t.Errorf("%s: %+v", name, got)
		}
	}
	response.CoverageFailure = failureKernelDrop
	if got := resolve(req); got.Mode != ModeFullScanFallback || got.ParentInvalidations != nil {
		t.Fatalf("dropped history: %+v", got)
	}
	response.CoverageFailure = ""
	req.SavedCursor.BaselineVersion = BaselineVersion
	if got := resolve(req); got.Mode != ModeLiveDaemon || got.ParentInvalidations != nil || got.DirtyIndex == nil || got.ShouldCommitID != 30 {
		t.Fatalf("current baseline: %+v", got)
	}
}
