package apfs

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAPFSAuditRejectsLivePaths(t *testing.T) {
	for _, p := range []string{"", DefaultDataVolume, t.TempDir()} {
		if _, release, err := OpenAuditSource(t.Context(), p, "fake", "uuid"); err == nil {
			defer release()
			t.Fatal("accepted live source")
		}
	}
}

// Only run on a disposable GitHub-hosted Mac. The fixture owns the mount.
// Borrowing it must neither drop that mount nor modify the captured view.
func TestAPFSAuditBorrowedMount(t *testing.T) {
	if os.Getenv("RESTIC_TEST_AUDIT_MOUNT") != "1" {
		t.Skip("requires ephemeral Mac")
	}
	dir, err := os.MkdirTemp("/private/tmp", "audit-source-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	p := filepath.Join(dir, "fixture")
	if err := os.WriteFile(p, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	h, err := CreateOrResumeSnapshot(t.Context(), SnapshotConfig{VolumePath: DefaultDataVolume})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Cleanup()
	if err := os.WriteFile(p, []byte("new data"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, release, err := OpenAuditSource(t.Context(), h.MountPoint, h.Name, "00000000-0000-0000-0000-000000000000"); err == nil {
		release()
		t.Fatal("wrong UUID accepted")
	}
	src, release, err := OpenAuditSource(t.Context(), h.MountPoint, h.Name, h.UUID)
	if err != nil {
		t.Fatal(err)
	}
	fi, err := src.Lstat(DefaultDataVolume + p)
	if closeErr := release(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if err != nil || fi.Size != 3 || !isMounted(h.MountPoint) {
		t.Fatal("borrowed snapshot was not preserved", err)
	}
}
