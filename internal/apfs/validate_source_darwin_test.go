package apfs

import (
	"os"
	"testing"
)

func TestPrivilegedSourceValidation(t *testing.T) {
	if os.Getenv("RESTIC_EPHEMERAL_MAC") != "1" || os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("disposable hosted Mac required")
	}
	ctx := t.Context()
	h, err := CreateOrResumeSnapshot(ctx, SnapshotConfig{VolumePath: DefaultDataVolume})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Cleanup()
	if err := h.ValidateSource(ctx); err != nil {
		t.Fatal(err)
	}
	// Simulate the mount pathname resolving to an ordinary directory while
	// retaining the real descriptor. Never force an unmount on the host.
	path := h.MountPoint
	h.MountPoint = t.TempDir()
	err = h.ValidateSource(ctx)
	h.MountPoint = path
	if err == nil {
		t.Fatal("accepted a replacement at the mount path")
	}
	if err := h.ValidateSource(ctx); err != nil {
		t.Fatal(err)
	}
	if err := h.Cleanup(); err != nil {
		t.Fatal(err)
	}
	if h.ValidateSource(ctx) == nil {
		t.Fatal("accepted a closed handle")
	}
}
