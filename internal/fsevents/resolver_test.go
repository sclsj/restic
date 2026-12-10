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
			HasParentSnapshot: true,
			ParentSnapshotID:  "snap-1",
			ParentSnapshotAt:  now.Add(-2 * time.Hour),
			SavedCursor:       CursorState{EventID: 4200, VolumeUUID: volUUID, SnapshotID: "snap-1"},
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
			HasParentSnapshot: true,
			ParentSnapshotID:  "snap-1",
			SavedCursor:       CursorState{EventID: 4100, VolumeUUID: volUUID, SnapshotID: "snap-1"},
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
			HasParentSnapshot: true,
			ParentSnapshotID:  "snap-1",
			SavedCursor:       CursorState{EventID: 4300, VolumeUUID: volUUID, SnapshotID: "snap-1"},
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

	// Mode 3b: Daemon NOT running + NO saved cursor (or cursor bound to a different snapshot)
	// -> anchor directly to parent snapshot timestamp via LookupIDBeforeTime!
	t.Run("Mode3b_DiskHistoryAnchoredToParentSnapshotTime", func(t *testing.T) {
		deps := baseDeps()
		deps.QueryDaemon = func(context.Context, uint64, string) (*IPCResponse, error) {
			return nil, errors.New("daemon stopped")
		}
		var probedTime time.Time
		deps.LookupIDBeforeTime = func(_ string, tm time.Time) (uint64, error) {
			probedTime = tm
			return 3800, nil
		}
		deps.ReplayFromDisk = func(_ context.Context, _ []string, sinceID uint64, _ string) (*IPCResponse, error) {
			if sinceID != 3800 {
				t.Fatalf("expected sinceID=3800 from snapshot time lookup, got %d", sinceID)
			}
			return &IPCResponse{
				CurrentEventID: 5000,
				VolumeUUID:     volUUID,
				HistoryDone:    true,
				DirtyPaths:     []DirtyEntry{{Path: "/Users/alice/Code"}},
			}, nil
		}
		snapTime := now.Add(-6 * time.Hour)
		res := ResolveIncrementalPlan(ctx, ResolveRequest{
			Targets:           []string{"/Users/alice"},
			HasParentSnapshot: true,
			ParentSnapshotID:  "snap-2",
			ParentSnapshotAt:  snapTime,
			// Saved cursor belongs to an older pruned snapshot -> must ignore it and use snap-2 timestamp!
			SavedCursor: CursorState{EventID: 9999, VolumeUUID: volUUID, SnapshotID: "snap-old"},
			Now:         now,
		}, deps)

		if res.Mode != ModeDiskHistory || res.DirtyIndex == nil {
			t.Fatalf("expected ModeDiskHistory via parent snapshot time, got %+v", res)
		}
		wantProbe := snapTime.Add(-SnapshotTimeSafetyMargin)
		if !probedTime.Equal(wantProbe) {
			t.Fatalf("expected safety-margined probe time %v, got %v", wantProbe, probedTime)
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
			HasParentSnapshot: true,
			ParentSnapshotID:  "snap-1",
			SavedCursor:       CursorState{EventID: 4000, VolumeUUID: "OLD-UUID-9999", SnapshotID: "snap-1"},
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
			HasParentSnapshot: true,
			ParentSnapshotID:  "snap-1",
			SavedCursor:       CursorState{EventID: 4000, VolumeUUID: volUUID, SnapshotID: "snap-1"},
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
