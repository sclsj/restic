package apfs

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/restic/restic/internal/fs"
)

// OpenAuditSource only borrows an existing read-only mount. No snapshot
// lifecycle operation (even Cleanup on an error) belongs to the auditor.
func OpenAuditSource(ctx context.Context, mount, name, uuid string) (*SnapshotFS, func() error, error) {
	if !filepath.IsAbs(mount) || name == "" || uuid == "" {
		return nil, nil, fmt.Errorf("missing APFS audit identity")
	}
	mount, err := filepath.EvalSymlinks(mount)
	if err != nil {
		return nil, nil, err
	}
	var live syscall.Statfs_t
	if err = syscall.Statfs(DefaultDataVolume, &live); err != nil {
		return nil, nil, err
	}
	device := statfsString(live.Mntfromname[:])
	if statfsString(live.Fstypename[:]) != "apfs" || statfsString(live.Mntonname[:]) != DefaultDataVolume || !strings.HasPrefix(device, "/dev/") || strings.Contains(device, "@") {
		return nil, nil, fmt.Errorf("unverified Data volume")
	}
	var src syscall.Stat_t
	if err = syscall.Stat(DefaultDataVolume, &src); err != nil {
		return nil, nil, err
	}
	f, err := os.OpenFile(mount, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, nil, err
	}
	keep := false
	defer func() {
		if !keep {
			_ = f.Close()
		}
	}()
	var mounted syscall.Statfs_t
	if err = syscall.Fstatfs(int(f.Fd()), &mounted); err != nil {
		return nil, nil, err
	}
	if err = verifySnapshotMount(mounted, mount, name, device); err != nil {
		return nil, nil, err
	}
	var st syscall.Stat_t
	if err = syscall.Fstat(int(f.Fd()), &st); err != nil {
		return nil, nil, err
	}
	if st.Dev == 0 || src.Dev == 0 || st.Dev == src.Dev {
		return nil, nil, fmt.Errorf("unverified snapshot device")
	}
	snapshots, err := listSnapshotUUIDs(ctx, device)
	if err != nil {
		return nil, nil, err
	}
	if err = verifyPersistentSnapshot(snapshots, name, uuid); err != nil {
		return nil, nil, err
	}
	h := &SnapshotHandle{Name: name, UUID: uuid, VolumePath: DefaultDataVolume, MountPoint: mount, deviceID: uint64(st.Dev), sourceDeviceID: uint64(src.Dev), sourceMount: mountIdentity(&live), pinFD: -1}
	keep = true
	return NewSnapshotFS(fs.NewLocal(), h), f.Close, nil
}
