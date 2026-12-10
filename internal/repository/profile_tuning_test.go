package repository

import (
	"testing"
	"time"
)

func TestResolveStorageProfile(t *testing.T) {
	box, err := ResolveStorageProfile("auto", "rclone:box:backups/mac")
	if err != nil || box == nil || box.Name != "box" {
		t.Fatalf("expected auto->box, got (%+v, %v)", box, err)
	}
	if box.PackSizeMiB != 32 || box.UploadWorkers != 8 || box.CoalesceMaxGapKiB != 1024 {
		t.Fatalf("unexpected Box profile parameters: %+v", box)
	}

	od, err := ResolveStorageProfile("auto", "rclone:OneDriveB:restic")
	if err != nil || od == nil || od.Name != "onedriveb" {
		t.Fatalf("expected auto->onedriveb, got (%+v, %v)", od, err)
	}
	if od.PackSizeMiB != 64 || od.UploadWorkers != 4 || od.CoalesceMaxGapKiB != 64 || !od.PreferParallelSmallRange {
		t.Fatalf("unexpected OneDriveB profile parameters: %+v", od)
	}

	none, err := ResolveStorageProfile("none", "rclone:box:backups")
	if err != nil || none != nil {
		t.Fatalf("expected nil for profile=none, got (%+v, %v)", none, err)
	}

	if _, err := ResolveStorageProfile("invalid-provider", ""); err == nil {
		t.Fatal("expected error for unknown storage profile")
	}
}

func TestAdaptiveThrottleControllerAIMD(t *testing.T) {
	ctrl := NewAdaptiveThrottleController(2, 8)
	if got := ctrl.CurrentWorkers(); got != 8 {
		t.Fatalf("expected initial workers 8, got %d", got)
	}

	// First 429 halves workers from 8 -> 4.
	w, wait := ctrl.OnThrottle(10 * time.Millisecond)
	if w != 4 || wait <= 0 {
		t.Fatalf("expected halved workers 4 and positive wait, got (%d, %v)", w, wait)
	}

	// Second 429 halves workers from 4 -> 2 (minWorkers floor).
	w, _ = ctrl.OnThrottle(10 * time.Millisecond)
	if w != 2 {
		t.Fatalf("expected floor workers 2, got %d", w)
	}

	// Wait for cooldown to expire, then verify +1 additive increase after 16 successes.
	time.Sleep(15 * time.Millisecond)
	for i := 0; i < 16; i++ {
		ctrl.OnSuccess()
	}
	if got := ctrl.CurrentWorkers(); got != 3 {
		t.Fatalf("expected workers to recover to 3 after 16 clean transfers, got %d", got)
	}
}
