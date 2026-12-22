package fsevents

import (
	"context"
	"testing"
)

// Successful delivery only covers events the filesystem has emitted.
// Neither an unrelated event nor a shallow sibling mark covers an open writer.
func TestWriterHistorySuccessfulButSilent(t *testing.T) {
	c, err := newDataCoverage([]mountCoverage{{apfsDataVolumePrefix, true}})
	if err != nil {
		t.Fatal(err)
	}
	req := ResolveRequest{Targets: []string{apfsDataVolumePrefix}, HasParentSnapshot: true, ParentSnapshotID: "P", Selection: "S", SnapshotSource: true, SourceBoundary: 20, SourceVolumeUUID: "V"}
	base := DataBaseline{Cursor: CursorState{BaselineVersion: BaselineVersion, EventID: 10, SnapshotID: "P", Selection: "S", VolumeUUID: "V"}, Recheck: map[string]bool{}}
	const writer = "/synthetic/quiet/open"
	for _, tc := range []struct {
		name, event                string
		recheck, skipDir, skipFile bool
	}{
		{"unvisited", "/elsewhere/sentinel", false, true, true},
		{"sibling", "/synthetic/quiet/sentinel", false, false, true},
		{"prior-exclusion", "/elsewhere/sentinel", true, false, false},
		{"writer", "/synthetic/quiet/open", false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prev := base
			if tc.recheck {
				prev.Recheck = map[string]bool{apfsDataVolumePrefix + "/synthetic/quiet": true}
			}
			deps := ResolverDeps{GetCurrentEventID: func() uint64 { return 30 }, GetVolumeUUID: func(string) (string, error) { return "V", nil },
				ReplayFromDisk: func(context.Context, []string, uint64, string) (*IPCResponse, error) {
					return &IPCResponse{HistoryDone: true, CurrentEventID: 30, VolumeUUID: "V", DirtyPaths: []DirtyEntry{{Path: apfsDataVolumePrefix + tc.event}}}, nil
				}}
			p := c.resolve(t.Context(), req, prev, false, deps)
			if p.Mode != ModeDiskHistory || p.DirtyIndex == nil || p.DirtyIndex.ShouldSkipDir("/synthetic/quiet") != tc.skipDir || p.DirtyIndex.ShouldSkipDir(writer) != tc.skipFile {
				t.Fatalf("unexpected coverage %+v", p)
			}
			prev.Increments = maxIncrements
			p = c.resolve(t.Context(), req, prev, false, deps)
			if p.DirtyIndex != nil || p.Mode != ModeFullScanFallback {
				t.Fatal("missed periodic consistency check")
			}
		})
	}
}
