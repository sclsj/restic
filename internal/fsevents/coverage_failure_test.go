package fsevents

import (
	"context"
	"strings"
	"testing"
)

// A fresh disk stream that reached HistoryDone could still be missing the
// events that caused the live daemon to reject this exact window.
func TestDaemonRejectionCannotBeOverriddenByDisk(t *testing.T) {
	req := ResolveRequest{
		Targets: []string{"/Users/test"}, HasParentSnapshot: true, ParentSnapshotID: "parent",
		Selection: "selection", SnapshotSource: true, SourceBoundary: 150, SourceVolumeUUID: "v",
		SavedCursor: CursorState{BaselineVersion: BaselineVersion, Selection: "selection",
			EventID: 100, VolumeUUID: "v", SnapshotID: "parent"},
	}
	for _, tc := range []struct {
		want  string
		alter func(*IPCResponse)
	}{
		{"full scan requested", func(r *IPCResponse) { r.FullScanRequired = true }},
		{failureUserDrop, func(r *IPCResponse) { r.FullScanRequired = true; r.CoverageFailure = failureUserDrop }},
		{failureKernelDrop, func(r *IPCResponse) { r.CoverageFailure = failureKernelDrop }},
		{"unknown history failure", func(r *IPCResponse) { r.CoverageFailure = "\nprivate" }},
		{"volume identity mismatch", func(r *IPCResponse) { r.VolumeUUID = "other" }},
		{"historical replay incomplete", func(r *IPCResponse) { r.HistoryDone = false }},
		{"delivery watermark 199 behind required boundary 200", func(r *IPCResponse) { r.CurrentEventID = 199 }},
		{"retained history starts at 101 after parent cursor 100", func(r *IPCResponse) { r.MinEventID = 101 }},
		{"watch roots do not cover targets", func(r *IPCResponse) { r.WatchPaths = []string{"/Users/other"} }},
	} {
		t.Run(tc.want, func(t *testing.T) {
			resp := IPCResponse{CurrentEventID: 300, MinEventID: 50, VolumeUUID: "v", HistoryDone: true,
				WatchPaths: req.Targets, DirtyPaths: []DirtyEntry{{Path: "/Users/test/discard-me"}}}
			tc.alter(&resp)
			plan := ResolveIncrementalPlan(context.Background(), req, ResolverDeps{
				GetCurrentEventID: func() uint64 { return 200 },
				GetVolumeUUID:     func(string) (string, error) { return "v", nil },
				QueryDaemon:       func(context.Context, uint64, string) (*IPCResponse, error) { return &resp, nil },
				ReplayFromDisk: func(context.Context, []string, uint64, string) (*IPCResponse, error) {
					t.Error("explicitly rejected daemon window retried via generic disk replay")
					return &IPCResponse{CurrentEventID: 400, VolumeUUID: "v", HistoryDone: true}, nil
				},
			})
			if !strings.Contains(plan.Reason, tc.want) || strings.Contains(plan.Reason, "private") {
				t.Fatalf("unexpected diagnostic %q", plan.Reason)
			}
			if plan.Mode != ModeFullScanFallback || !plan.UsedDaemon || plan.DirtyIndex != nil || plan.DirtyCount != 0 ||
				plan.ShouldCommitID != 0 || plan.NextCursor != 200 {
				t.Fatalf("untrusted coverage or cursor survived rejection: %+v", plan)
			}
			ClampCursorForAPFSSnapshot(&plan, req.SourceBoundary, true)
			if plan.NextCursor != req.SourceBoundary || plan.ShouldCommitID != 0 {
				t.Fatalf("invalid snapshot fallback boundary: %+v", plan)
			}
		})
	}
}
