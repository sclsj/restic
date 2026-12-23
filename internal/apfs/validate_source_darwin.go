package apfs

import (
	"context"
	"fmt"
	"syscall"
)

// ValidateSource is a final check after source reads, not a lease on the
// snapshot. A descriptor can outlive the mount at its original pathname.
func (h *SnapshotHandle) ValidateSource(ctx context.Context) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || h.pinFD < 0 {
		return fmt.Errorf("apfs: snapshot handle is closed")
	}
	var live syscall.Statfs_t
	if err := syscall.Statfs(h.VolumePath, &live); err != nil {
		return fmt.Errorf("apfs: source volume unavailable: %w", err)
	}
	if mountIdentity(&live) != h.sourceMount {
		return fmt.Errorf("apfs: source volume mount changed")
	}
	ids, err := listSnapshotUUIDs(ctx, h.sourceMount.from)
	if err != nil {
		return err
	}
	if err := verifyPersistentSnapshot(ids, h.Name, h.UUID); err != nil {
		return err
	}
	return h.checkMountLocked()
}

// Caller holds h.mu. Verify the original descriptor and the current path,
// including which filesystem is now visible at that path.
func (h *SnapshotHandle) checkMountLocked() error {
	var held, path syscall.Statfs_t
	var fdInfo, pathInfo syscall.Stat_t
	if err := syscall.Fstatfs(h.pinFD, &held); err != nil {
		return fmt.Errorf("apfs: lost snapshot mount descriptor: %w", err)
	}
	if err := verifySnapshotMount(held, h.MountPoint, h.Name, h.sourceMount.from); err != nil {
		return err
	}
	if err := syscall.Fstat(h.pinFD, &fdInfo); err != nil {
		return fmt.Errorf("apfs: snapshot descriptor unavailable: %w", err)
	}
	if err := syscall.Statfs(h.MountPoint, &path); err != nil {
		return fmt.Errorf("apfs: snapshot mount path unavailable: %w", err)
	}
	if err := syscall.Lstat(h.MountPoint, &pathInfo); err != nil {
		return fmt.Errorf("apfs: snapshot mount root unavailable: %w", err)
	}
	if h.deviceID == 0 || uint64(fdInfo.Dev) != h.deviceID || fdInfo.Dev != pathInfo.Dev ||
		fdInfo.Ino != pathInfo.Ino || mountIdentity(&held) != mountIdentity(&path) {
		return fmt.Errorf("apfs: snapshot mount lost or replaced")
	}
	return verifySnapshotMount(path, h.MountPoint, h.Name, h.sourceMount.from)
}
