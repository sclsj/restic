//go:build darwin

package apfs

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestVerifyLiveVolumePermissionFallback(t *testing.T) {
	dir := t.TempDir()
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		t.Fatal(err)
	}
	if statfsString(st.Fstypename[:]) != "apfs" {
		t.Skip("test fixture requires APFS")
	}
	source := mountIdentity(&st)
	h := &SnapshotHandle{sourceDeviceID: 42, sourceMount: source}
	path := filepath.Join(dir, "protected")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}

	// Simulate the lstat result while using real kernel statfs probes.
	for _, denied := range []error{syscall.EPERM, syscall.EACCES} {
		if err := h.verifyLiveVolume(path, 0, denied); err != nil {
			t.Fatalf("same mount with %v: %v", denied, err)
		}
	}
	if err := h.verifyLiveVolume(path, 41, nil); err == nil {
		t.Fatal("a known device mismatch must never use statfs fallback")
	}
	if err := h.verifyLiveVolume(path, 42, nil); err != nil {
		t.Fatal(err)
	}
	if err := h.verifyLiveVolume(path, 0, syscall.EIO); !errors.Is(err, syscall.EIO) {
		t.Fatalf("unexpected live I/O result: %v", err)
	}
	deleted := filepath.Join(dir, "deleted")
	if err := h.verifyLiveVolume(deleted, 0, syscall.ENOENT); err != nil {
		t.Fatalf("post-snapshot deletion: %v", err)
	}
	if err := h.verifyLiveVolume(deleted, 0, syscall.EPERM); err == nil {
		t.Fatal("parent mount alone authorized an unverified target")
	}
	link := filepath.Join(dir, "foreign")
	if err := os.Symlink("/dev", link); err != nil {
		t.Fatal(err)
	}
	if err := h.verifyLiveVolume(link, 0, syscall.EPERM); err == nil {
		t.Fatal("accepted a target on devfs")
	}
	for name, mutate := range map[string]func(*sourceMountIdentity){
		"missing":        func(m *sourceMountIdentity) { *m = sourceMountIdentity{} },
		"fsid":           func(m *sourceMountIdentity) { m.id.Val[1] ^= 1 },
		"backing device": func(m *sourceMountIdentity) { m.from += "-other" },
		"mount point":    func(m *sourceMountIdentity) { m.on += "-other" },
	} {
		t.Run(name, func(t *testing.T) {
			changed := source
			mutate(&changed)
			wrong := &SnapshotHandle{sourceDeviceID: 42, sourceMount: changed}
			if err := wrong.verifyLiveVolume(path, 0, syscall.EPERM); err == nil {
				t.Fatal("accepted missing or mismatched source identity")
			}
		})
	}
}
