package fsevents

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestResolveIncrementalPlanAllFourModesAndEdgeCases(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	const volUUID = "11111111-2222-3333-4444-555555555555"

	baseDeps := func() ResolverDeps {
		return ResolverDeps{
			GetCurrentEventID: func() uint64 { return 5000 },
			GetVolumeUUID:     func(string) (string, error) { return volUUID, nil },
		}
	}

	// Mode 1: Live running fseventsd daemon (fine-grained file events).
	t.Run("Mode1_LiveDaemon", func(t *testing.T) {
		deps := baseDeps()
		deps.QueryDaemon = func(_ context.Context, sinceID uint64, gotUUID string) (*IPCResponse, error) {
			if sinceID != 4200 || gotUUID != volUUID {
				t.Fatalf("unexpected daemon query args: since=%d uuid=%s", sinceID, gotUUID)
			}
			return &IPCResponse{
				CurrentEventID: 5000,
				VolumeUUID:     volUUID,
				HistoryDone:    true,
				Mode:           string(ModeLiveDaemon),
 WatchPaths: []string{"/Users/alice"},
				DirtyPaths: []DirtyEntry{
					{Path: "/Users/alice/Projects/app/main.go", Flags: 0x00010000},
				},
			}, nil
		}
		res := ResolveIncrementalPlan(ctx, ResolveRequest{
			Targets:           []string{"/Users/alice"},
			Selection:         "test-selection",
			HasParentSnapshot: true,
			ParentSnapshotID:  "snap-1",
			ParentSnapshotAt:  now.Add(-2 * time.Hour),
			SavedCursor:       CursorState{BaselineVersion: BaselineVersion, Selection: "test-selection", EventID: 4200, VolumeUUID: volUUID, SnapshotID: "snap-1"},
			Now:               now,
		}, deps)

		if res.Mode != ModeLiveDaemon || !res.UsedDaemon || res.DirtyIndex == nil {
			t.Fatalf("expected ModeLiveDaemon with DirtyIndex, got %+v", res)
		}
		if res.DirtyIndex.ShouldSkipDir("/Users/alice/Projects/app") {
			t.Fatal("dirty dir must NOT be skipped")
		}
		if !res.DirtyIndex.ShouldSkipDir("/Users/alice/Pictures") {
			t.Fatal("clean sibling dir MUST be skipped")
		}
	})

	// Mode 2: Interrupted / restarted fseventsd daemon recovering after crash/reboot.
	t.Run("Mode2_InterruptedDaemonRecovery", func(t *testing.T) {
		deps := baseDeps()
		deps.QueryDaemon = func(_ context.Context, sinceID uint64, _ string) (*IPCResponse, error) {
			return &IPCResponse{
				CurrentEventID:       5000,
				VolumeUUID:           volUUID,
				HistoryDone:          true,
				ReplayedAfterRestart: true,
 WatchPaths: []string{"/Users/alice"},
				Mode:                 string(ModeInterruptedDaemon),
				DirtyPaths: []DirtyEntry{
					{Path: "/System/Volumes/Data/Users/alice/Work", MustScanSubDirs: true},
				},
			}, nil
		}
		res := ResolveIncrementalPlan(ctx, ResolveRequest{
			Targets:           []string{"/Users/alice"},
			Selection:         "test-selection",
			HasParentSnapshot: true,
			ParentSnapshotID:  "snap-1",
			SavedCursor:       CursorState{BaselineVersion: BaselineVersion, Selection: "test-selection", EventID: 4100, VolumeUUID: volUUID, SnapshotID: "snap-1"},
			Now:               now,
		}, deps)

		if res.Mode != ModeInterruptedDaemon || res.DirtyIndex == nil {
			t.Fatalf("expected ModeInterruptedDaemon, got %+v", res)
		}
		// Verify APFS /System/Volumes/Data firmlink normalization matches /Users/alice/Work AND subdirs.
		if res.DirtyIndex.ShouldSkipDir("/Users/alice/Work") || res.DirtyIndex.ShouldSkipDir("/Users/alice/Work/nested/deep") {
			t.Fatal("firmlink-normalized MustScanSubDirs directory and descendants must NOT be skipped")
		}
		if !res.DirtyIndex.ShouldSkipDir("/Users/alice/Music") {
			t.Fatal("unrelated clean dir MUST still be skipped")
		}
	})

	// Mode 3a: Daemon NOT running -> direct /.fseventsd on-disk replay from saved cursor.
	t.Run("Mode3a_DiskHistorySavedCursor", func(t *testing.T) {
		deps := baseDeps()
		deps.QueryDaemon = func(context.Context, uint64, string) (*IPCResponse, error) {
			return nil, errors.New("connect: no such file or directory")
		}
		deps.ReplayFromDisk = func(_ context.Context, watch []string, sinceID uint64, uuid string) (*IPCResponse, error) {
			if sinceID != 4300 || uuid != volUUID || len(watch) != 1 {
				t.Fatalf("unexpected disk replay args: watch=%v since=%d uuid=%s", watch, sinceID, uuid)
			}
			return &IPCResponse{
				CurrentEventID: 5000,
				VolumeUUID:     volUUID,
				HistoryDone:    true,
				Mode:           string(ModeDiskHistory),
				DirtyPaths: []DirtyEntry{
					{Path: "/Users/alice/Docs"}, // coarse folder-level event
				},
			}, nil
		}
		res := ResolveIncrementalPlan(ctx, ResolveRequest{
			Targets:           []string{"/Users/alice"},
			Selection:         "test-selection",
			HasParentSnapshot: true,
			ParentSnapshotID:  "snap-1",
			SavedCursor:       CursorState{BaselineVersion: BaselineVersion, Selection: "test-selection", EventID: 4300, VolumeUUID: volUUID, SnapshotID: "snap-1"},
			Now:               now,
		}, deps)

		if res.Mode != ModeDiskHistory || res.UsedDaemon || res.DirtyIndex == nil {
			t.Fatalf("expected ModeDiskHistory without daemon, got %+v", res)
		}
		if res.DirtyIndex.ShouldSkipDir("/Users/alice/Docs") {
			t.Fatal("coarse dirty directory must be walked")
		}
		if !res.DirtyIndex.ShouldSkipDir("/Users/alice/Videos") {
			t.Fatal("clean sibling directory must be skipped even in coarse disk replay")
		}
	})

	// Timestamp-only replay is no longer authorized without an exact certificate.
	t.Run("Mode3b_RejectTimestampOnlyParent", func(t *testing.T) {
		deps := baseDeps()
		deps.LookupIDBeforeTime = func(string, time.Time) (uint64, error) {
			t.Fatal("timestamp must not authorize reuse")
			return 0, nil
		}
		deps.ReplayFromDisk = func(context.Context, []string, uint64, string) (*IPCResponse, error) {
			t.Fatal("unverified parent must not reach replay")
			return nil, nil
		}
		res := ResolveIncrementalPlan(ctx, ResolveRequest{
			Targets:           []string{"/Users/alice"},
			Selection:         "test-selection",
			HasParentSnapshot: true,
			ParentSnapshotID:  "snap-2",
			ParentSnapshotAt:  now.Add(-6 * time.Hour),
			SavedCursor: CursorState{BaselineVersion: BaselineVersion, Selection: "test-selection", EventID: 4000, VolumeUUID: volUUID, SnapshotID: "snap-old"},
			Now: now,
		}, deps)
		if res.Mode != ModeFullScanFallback || res.DirtyIndex != nil {
			t.Fatalf("unverified parent must be traversed, got %+v", res)
		}
	})

	// Mode 4a: First backup (no parent snapshot) -> full scan fallback, still records baseline cursor.
	t.Run("Mode4a_FirstBackupBaseline", func(t *testing.T) {
		res := ResolveIncrementalPlan(ctx, ResolveRequest{
			Targets:           []string{"/Users/alice"},
			HasParentSnapshot: false,
			Now:               now,
		}, baseDeps())
		if res.Mode != ModeFullScanFallback || res.DirtyIndex != nil {
			t.Fatalf("expected ModeFullScanFallback, got %+v", res)
		}
		if res.NextCursor != 5000 || res.VolumeUUID != volUUID {
			t.Fatalf("expected baseline cursor 5000 & UUID %s, got (%d, %s)", volUUID, res.NextCursor, res.VolumeUUID)
		}
	})

	// Mode 4b: Volume UUID mismatch (e.g. disk clone/reformat) -> safe full scan fallback.
	t.Run("Mode4b_VolumeUUIDMismatchFallback", func(t *testing.T) {
		res := ResolveIncrementalPlan(ctx, ResolveRequest{
			Targets:           []string{"/Users/alice"},
			Selection:         "test-selection",
			HasParentSnapshot: true,
			ParentSnapshotID:  "snap-1",
			SavedCursor:       CursorState{BaselineVersion: BaselineVersion, Selection: "test-selection", EventID: 4000, VolumeUUID: "OLD-UUID-9999", SnapshotID: "snap-1"},
			Now:               now,
		}, baseDeps())
		if res.Mode != ModeFullScanFallback || res.DirtyIndex != nil {
			t.Fatalf("expected ModeFullScanFallback on UUID mismatch, got %+v", res)
		}
	})

	// Mode 4c: Daemon reports kernel/user dropped or EventIDs wrapped -> safe full scan fallback.
	t.Run("Mode4c_DaemonDroppedOrWrappedFallback", func(t *testing.T) {
		deps := baseDeps()
		deps.QueryDaemon = func(context.Context, uint64, string) (*IPCResponse, error) {
			return &IPCResponse{
				CurrentEventID:   5000,
				VolumeUUID:       volUUID,
				FullScanRequired: true,
			}, nil
		}
		res := ResolveIncrementalPlan(ctx, ResolveRequest{
			Targets:           []string{"/Users/alice"},
			Selection:         "test-selection",
			HasParentSnapshot: true,
			ParentSnapshotID:  "snap-1",
			SavedCursor:       CursorState{BaselineVersion: BaselineVersion, Selection: "test-selection", EventID: 4000, VolumeUUID: volUUID, SnapshotID: "snap-1"},
			Now:               now,
		}, deps)
		if res.Mode != ModeFullScanFallback || res.DirtyIndex != nil {
			t.Fatalf("expected ModeFullScanFallback on FullScanRequired, got %+v", res)
		}
	})

	// Mode 4d: Parent snapshot older than MaxDiskHistoryAge -> safe full scan fallback.
	t.Run("Mode4d_StaleSnapshotOutsideTimeframeFallback", func(t *testing.T) {
		deps := baseDeps()
		deps.QueryDaemon = func(context.Context, uint64, string) (*IPCResponse, error) {
			return nil, errors.New("stopped")
		}
		res := ResolveIncrementalPlan(ctx, ResolveRequest{
			Targets:           []string{"/Users/alice"},
			Selection:         "test-selection",
			HasParentSnapshot: true,
			ParentSnapshotID:  "snap-ancient",
			ParentSnapshotAt:  now.Add(-90 * 24 * time.Hour),
			MaxDiskHistoryAge: 30 * 24 * time.Hour,
			Now:               now,
		}, deps)
		if res.Mode != ModeFullScanFallback || res.DirtyIndex != nil {
			t.Fatalf("expected ModeFullScanFallback for 90-day-old snapshot, got %+v", res)
		}
	})

	// Mode 4e: --force always forces full scan.
	t.Run("Mode4e_ForceFullScan", func(t *testing.T) {
		res := ResolveIncrementalPlan(ctx, ResolveRequest{
			Targets:           []string{"/Users/alice"},
			Selection:         "test-selection",
			HasParentSnapshot: true,
			ForceFullScan:     true,
			SavedCursor:       CursorState{EventID: 4200, VolumeUUID: volUUID},
			Now:               now,
		}, baseDeps())
		if res.Mode != ModeFullScanFallback || res.DirtyIndex != nil {
			t.Fatalf("expected ModeFullScanFallback on --force, got %+v", res)
		}
	})
}

func TestDirtyPathIndexFirmlinkAndRenameEdgeCases(t *testing.T) {
	// 1. APFS firmlink: daemon reports /System/Volumes/Data/Users/alice/notes.md while backup targets /Users/alice.
	idx := NewDirtyPathIndex([]DirtyEntry{
		{Path: "/System/Volumes/Data/Users/alice/Documents/notes.md", Flags: 0x00010000},
		// 2. Directory rename flag (0x00000800) must force recursive scanning of descendants even without MustScanSubDirs.
		{Path: "/Users/alice/RenamedDir", Flags: flagItemRenamedBit},
		// 3. Unicode / spaces in macOS paths.
		{Path: "/Users/alice/My Photos 2026/café 🏔️.jpg", Flags: 0x00010000},
	})

	mustWalk := []string{
		"/Users/alice",
		"/Users/alice/Documents",
		"/System/Volumes/Data/Users/alice/Documents",
		"/Users/alice/RenamedDir",
		"/Users/alice/RenamedDir/sub1/sub2",
		"/Users/alice/My Photos 2026",
	}
	for _, p := range mustWalk {
		if idx.ShouldSkipDir(p) {
			t.Fatalf("expected ShouldSkipDir(%q) == false", p)
		}
	}

	if !idx.ShouldSkipDir("/Users/alice/Untouched") {
		t.Fatal("expected /Users/alice/Untouched to be skipped")
	}

	// CursorState rich round-trip persistence.
	dir := t.TempDir()
	cPath := filepath.Join(dir, "cursor.json")
	want := CursorState{
		EventID:      123456789,
		VolumeUUID:   "AAAA-BBBB-CCCC",
		SnapshotID:   "deadbeef01",
		SnapshotTime: time.Date(2026, 12, 10, 8, 30, 0, 0, time.UTC),
		Mode:         string(ModeDiskHistory),
	}
	if err := SaveCursorState(cPath, want); err != nil {
		t.Fatalf("SaveCursorState: %v", err)
	}
	got := LoadCursorState(cPath)
	if got.EventID != want.EventID || got.VolumeUUID != want.VolumeUUID || got.SnapshotID != want.SnapshotID || got.Mode != want.Mode {
		t.Fatalf("CursorState mismatch: got %+v, want %+v", got, want)
	}
}

// Reproduces P1 bug: "An APFS backup records an event cursor newer than its source"
func TestClampCursorForAPFSSnapshot(t *testing.T) {
	// Case 1: Post-snapshot kernel EventID newer than pre-snapshot boundary -> clamped down.
	plan := ResolveResult{
		Mode:           ModeFullScanFallback,
		NextCursor:     9000,
		ShouldCommitID: 9000,
	}
	ClampCursorForAPFSSnapshot(&plan, 5000, true)
	if plan.NextCursor != 5000 || plan.ShouldCommitID != 5000 {
		t.Fatalf("expected cursor & commit clamped to 5000, got NextCursor=%d ShouldCommitID=%d", plan.NextCursor, plan.ShouldCommitID)
	}

	// Case 2: Resumed snapshot with missing/zero pre-snapshot boundary -> clears cursor completely.
	planResumed := ResolveResult{
		Mode:           ModeLiveDaemon,
		NextCursor:     9500,
		ShouldCommitID: 9500,
	}
	ClampCursorForAPFSSnapshot(&planResumed, 0, true)
	if planResumed.NextCursor != 0 || planResumed.ShouldCommitID != 0 {
		t.Fatalf("expected zeroed cursor when pre-snapshot boundary unknown, got %+v", planResumed)
	}

	// Case 3: No APFS snapshot active -> leaves cursor untouched.
	planLive := ResolveResult{
		Mode:           ModeLiveDaemon,
		NextCursor:     9500,
		ShouldCommitID: 9500,
	}
	ClampCursorForAPFSSnapshot(&planLive, 0, false)
	if planLive.NextCursor != 9500 || planLive.ShouldCommitID != 9500 {
		t.Fatalf("non-APFS plan should not be modified, got %+v", planLive)
	}
}

// Reproduces P1 bugs:
// - "An incomplete backup can become the next clean incremental baseline"
// - "A daemon watching another directory can certify a target as clean"
func TestResolveIncrementalPlanIncompleteParentAndWatchPathCoverage(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	const volUUID = "AAAA-1111"

	// 1. Incomplete parent snapshot must force full scan even when daemon & disk history are healthy.
	diskCalled := false
	daemonCalled := false
	deps := ResolverDeps{
		QueryDaemon: func(context.Context, uint64, string) (*IPCResponse, error) {
			daemonCalled = true
			return &IPCResponse{
				CurrentEventID: 6000,
				VolumeUUID:     volUUID,
				HistoryDone:    true,
				WatchPaths:     []string{"/Users/alice"},
			}, nil
		},
		ReplayFromDisk: func(context.Context, []string, uint64, string) (*IPCResponse, error) {
			diskCalled = true
			return &IPCResponse{CurrentEventID: 6000, VolumeUUID: volUUID, HistoryDone: true}, nil
		},
		GetCurrentEventID:  func() uint64 { return 6000 },
		GetVolumeUUID:      func(string) (string, error) { return volUUID, nil },
		LookupIDBeforeTime: func(string, time.Time) (uint64, error) { return 5500, nil },
	}
	resIncomplete := ResolveIncrementalPlan(ctx, ResolveRequest{
		Targets:           []string{"/Users/alice"},
		Selection:         "test-selection",
		HasParentSnapshot: true,
		ParentSnapshotID:  "snap-incomplete",
		ParentSnapshotAt:  now.Add(-5 * time.Minute),
		SavedCursor: CursorState{
			SnapshotID: "snap-incomplete",
			Incomplete: true,
			VolumeUUID: volUUID,
		},
		Now: now,
	}, deps)
	if resIncomplete.Mode != ModeFullScanFallback || resIncomplete.DirtyIndex != nil {
		t.Fatalf("incomplete parent snapshot must force full scan, got %+v", resIncomplete)
	}
	if daemonCalled || diskCalled {
		t.Fatalf("incomplete parent must short-circuit before daemon/disk replay (daemon=%v disk=%v)", daemonCalled, diskCalled)
	}

	// 2. Daemon watching a sibling directory on the same volume must NOT certify target as clean!
	depsSibling := deps
	depsSibling.QueryDaemon = func(context.Context, uint64, string) (*IPCResponse, error) {
		return &IPCResponse{
			CurrentEventID: 6000,
			VolumeUUID:     volUUID,
			HistoryDone:    true,
			WatchPaths:     []string{"/Users/bob"}, // sibling directory!
			DirtyPaths:     nil,
		}, nil
	}
	resSibling := ResolveIncrementalPlan(ctx, ResolveRequest{
		Targets:           []string{"/Users/alice"},
		Selection:         "test-selection",
		HasParentSnapshot: true,
		ParentSnapshotID:  "snap-ok",
		SavedCursor:       CursorState{BaselineVersion: BaselineVersion, Selection: "test-selection", EventID: 5000, VolumeUUID: volUUID, SnapshotID: "snap-ok"},
		Now:               now,
	}, depsSibling)
	if resSibling.Mode != ModeFullScanFallback || resSibling.DirtyIndex != nil {
		t.Fatalf("daemon watching sibling /Users/bob must not certify /Users/alice clean, got %+v", resSibling)
	}

	// 3. Daemon watching an ancestor via APFS Data firmlink DOES cover /Users/alice.
	depsFirmlink := deps
	depsFirmlink.QueryDaemon = func(context.Context, uint64, string) (*IPCResponse, error) {
		return &IPCResponse{
			CurrentEventID: 6000,
			VolumeUUID:     volUUID,
			HistoryDone:    true,
			WatchPaths:     []string{"/System/Volumes/Data/Users"},
			DirtyPaths:     []DirtyEntry{{Path: "/Users/alice/changed.txt"}},
		}, nil
	}
	resFirmlink := ResolveIncrementalPlan(ctx, ResolveRequest{
		Targets:           []string{"/Users/alice"},
		Selection:         "test-selection",
		HasParentSnapshot: true,
		ParentSnapshotID:  "snap-ok",
		SavedCursor:       CursorState{BaselineVersion: BaselineVersion, Selection: "test-selection", EventID: 5000, VolumeUUID: volUUID, SnapshotID: "snap-ok"},
		Now:               now,
	}, depsFirmlink)
	if resFirmlink.Mode != ModeLiveDaemon || resFirmlink.DirtyIndex == nil {
		t.Fatalf("expected ModeLiveDaemon when daemon watches firmlinked ancestor, got %+v", resFirmlink)
	}
}

// Reproduces P1 bug: "Changing exclusions can leave newly included files out indefinitely"
func TestResolveIncrementalPlanSelectionChangeForcesFullScan(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	const volUUID = "AAAA-2222"

	deps := ResolverDeps{
		QueryDaemon: func(context.Context, uint64, string) (*IPCResponse, error) {
			return &IPCResponse{
				CurrentEventID: 7000,
				VolumeUUID:     volUUID,
				HistoryDone:    true,
				WatchPaths:     []string{"/Users/alice"},
				DirtyPaths:     nil,
			}, nil
		},
		ReplayFromDisk: func(context.Context, []string, uint64, string) (*IPCResponse, error) {
			return &IPCResponse{CurrentEventID: 7000, VolumeUUID: volUUID, HistoryDone: true}, nil
		},
		GetCurrentEventID:  func() uint64 { return 7000 },
		GetVolumeUUID:      func(string) (string, error) { return volUUID, nil },
		LookupIDBeforeTime: func(string, time.Time) (uint64, error) { return 6500, nil },
	}

	// Same selection fingerprint -> fast-path live-daemon allowed.
	resSame := ResolveIncrementalPlan(ctx, ResolveRequest{
		Targets:           []string{"/Users/alice"},
		Selection:         "sel-hash-v1",
		HasParentSnapshot: true,
		ParentSnapshotID:  "snap-1",
		SavedCursor: CursorState{
			BaselineVersion: BaselineVersion,
			Selection:  "sel-hash-v1",
			EventID:    6000,
			VolumeUUID: volUUID,
			SnapshotID: "snap-1",
		},
		Now: now,
	}, deps)
	if resSame.Mode != ModeLiveDaemon {
		t.Fatalf("expected ModeLiveDaemon when Selection matches, got %+v", resSame)
	}

	// Changed selection (e.g. exclusion removed) -> MUST force full scan so newly included files are backed up.
	resChanged := ResolveIncrementalPlan(ctx, ResolveRequest{
		Targets:           []string{"/Users/alice"},
		Selection:         "sel-hash-v2",
		HasParentSnapshot: true,
		ParentSnapshotID:  "snap-1",
		SavedCursor: CursorState{
			BaselineVersion: BaselineVersion,
			Selection:  "sel-hash-v1",
			EventID:    6000,
			VolumeUUID: volUUID,
			SnapshotID: "snap-1",
		},
		Now: now,
	}, deps)
	if resChanged.Mode != ModeFullScanFallback || resChanged.DirtyIndex != nil {
		t.Fatalf("changed selection must force ModeFullScanFallback, got %+v", resChanged)
	}

	// Missing selection on legacy cursor -> MUST force one clean full scan.
	resLegacy := ResolveIncrementalPlan(ctx, ResolveRequest{
		Targets:           []string{"/Users/alice"},
		Selection:         "sel-hash-v2",
		HasParentSnapshot: true,
		ParentSnapshotID:  "snap-1",
		SavedCursor: CursorState{
			EventID:    6000,
			VolumeUUID: volUUID,
			SnapshotID: "snap-1",
		},
		Now: now,
	}, deps)
	if resLegacy.Mode != ModeFullScanFallback || resLegacy.DirtyIndex != nil {
		t.Fatalf("legacy cursor without Selection must force ModeFullScanFallback, got %+v", resLegacy)
	}

	// Verify Selection and Incomplete round-trip in SaveCursorState / LoadCursorState.
	cPath := filepath.Join(t.TempDir(), "cursor.json")
	want := CursorState{
		Selection:  "sel-hash-v2",
		EventID:    7000,
		VolumeUUID: volUUID,
		SnapshotID: "snap-2",
		Incomplete: true,
	}
	if err := SaveCursorState(cPath, want); err != nil {
		t.Fatalf("SaveCursorState: %v", err)
	}
	got := LoadCursorState(cPath)
	if got.Selection != want.Selection || got.Incomplete != want.Incomplete {
		t.Fatalf("CursorState round-trip lost Selection/Incomplete: got %+v, want %+v", got, want)
	}
}

func TestBaselineCertificateFailsClosed(t *testing.T) {
	const uuid = "volume-1"
	base := ResolveRequest{
		Targets: []string{"/Users/alice"}, Selection: "selection",
		HasParentSnapshot: true, ParentSnapshotID: "parent",
		SavedCursor: CursorState{BaselineVersion: BaselineVersion, Selection: "selection",
			EventID: 100, VolumeUUID: uuid, SnapshotID: "parent"},
	}
	cases := []struct {
		name string
		mutate func(*ResolveRequest)
	}{
		{"missing cache", func(r *ResolveRequest) { r.SavedCursor = CursorState{} }},
		{"old schema", func(r *ResolveRequest) { r.SavedCursor.BaselineVersion = 0 }},
		{"other parent same selection", func(r *ResolveRequest) { r.ParentSnapshotID = "other" }},
		{"unknown parent", func(r *ResolveRequest) { r.ParentSnapshotID = "" }},
		{"incomplete", func(r *ResolveRequest) { r.SavedCursor.Incomplete = true }},
		{"missing selection", func(r *ResolveRequest) { r.Selection = "" }},
		{"changed selection", func(r *ResolveRequest) { r.Selection = "changed" }},
		{"unknown UUID", func(r *ResolveRequest) { r.SavedCursor.VolumeUUID = "" }},
		{"future cursor", func(r *ResolveRequest) { r.SavedCursor.EventID = 201 }},
		{"zero cursor", func(r *ResolveRequest) { r.SavedCursor.EventID = 0 }},
		{"older immutable source", func(r *ResolveRequest) {
			r.SnapshotSource = true
			r.SourceBoundary = 99
			r.SourceVolumeUUID = uuid
		}},
		{"unknown immutable source boundary", func(r *ResolveRequest) {
			r.SnapshotSource = true
			r.SourceVolumeUUID = uuid
		}},
		{"other immutable source volume", func(r *ResolveRequest) {
			r.SnapshotSource = true
			r.SourceBoundary = 150
			r.SourceVolumeUUID = "other"
		}},
		{"multiple volumes", func(r *ResolveRequest) { r.Targets = []string{"/Users/alice", "/Volumes/other"} }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := base
			tc.mutate(&req)
			deps := ResolverDeps{
				GetCurrentEventID: func() uint64 { return 200 },
				GetVolumeUUID: func(path string) (string, error) {
					if path == "/Volumes/other" { return "other", nil }
					return uuid, nil
				},
				QueryDaemon: func(context.Context, uint64, string) (*IPCResponse, error) {
					t.Fatal("invalid baseline reached daemon")
					return nil, nil
				},
				ReplayFromDisk: func(context.Context, []string, uint64, string) (*IPCResponse, error) {
					t.Fatal("invalid baseline reached disk replay")
					return nil, nil
				},
				LookupIDBeforeTime: func(string, time.Time) (uint64, error) {
					t.Fatal("invalid baseline reached timestamp lookup")
					return 0, nil
				},
			}
			got := ResolveIncrementalPlan(context.Background(), req, deps)
			if got.Mode != ModeFullScanFallback || got.DirtyIndex != nil {
				t.Fatalf("unsafe reuse: %+v", got)
			}
		})
	}
}

func TestCertifiedBaselineRejectsUnprovenDelivery(t *testing.T) {
	const uuid = "volume-1"
	req := ResolveRequest{
		Targets: []string{"/Users/alice"}, Selection: "selection",
		HasParentSnapshot: true, ParentSnapshotID: "parent",
		SavedCursor: CursorState{BaselineVersion: BaselineVersion, Selection: "selection",
			EventID: 100, VolumeUUID: uuid, SnapshotID: "parent"},
	}
	for _, tc := range []struct {
		name string
		mutate func(*IPCResponse)
	}{
		{"missing watermark", func(r *IPCResponse) { r.CurrentEventID = 0 }},
		{"old watermark", func(r *IPCResponse) { r.CurrentEventID = 199 }},
		{"missing volume identity", func(r *IPCResponse) { r.VolumeUUID = "" }},
		{"history starts too late", func(r *IPCResponse) { r.MinEventID = 101 }},
		{"incomplete replay", func(r *IPCResponse) { r.HistoryDone = false }},
		{"unrelated watch", func(r *IPCResponse) { r.WatchPaths = []string{"/Users/bob"} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp := IPCResponse{CurrentEventID: 200, MinEventID: 90, VolumeUUID: uuid,
				HistoryDone: true, WatchPaths: []string{"/Users/alice"}}
			tc.mutate(&resp)
			deps := ResolverDeps{
				GetCurrentEventID: func() uint64 { return 200 },
				GetVolumeUUID: func(string) (string, error) { return uuid, nil },
				QueryDaemon: func(context.Context, uint64, string) (*IPCResponse, error) { return &resp, nil },
			}
			got := ResolveIncrementalPlan(context.Background(), req, deps)
			if got.DirtyIndex != nil || got.Mode != ModeFullScanFallback {
				t.Fatalf("unsafe delivery accepted: %+v", got)
			}
		})
	}
}

func TestDirtyPathIndexConservativeUnicodeAndCase(t *testing.T) {
	idx := NewDirtyPathIndex([]DirtyEntry{{Path: "/Users/alice/Folder/caf\u00e9/doc.txt"}})
	for _, p := range []string{"/Users/alice/folder", "/Users/alice/FOLDER/cafe\u0301"} {
		if idx.ShouldSkipDir(p) {
			t.Fatalf("possibly equivalent dirty directory %q must be traversed", p)
		}
	}
	if !idx.ShouldSkipDir("/Users/alice/Other") {
		t.Fatal("unrelated clean directory should remain eligible")
	}
}
