//go:build darwin

package apfs

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// Capture the kernel mount identity from the same statfs result validated
// when creating or resuming the snapshot. Do not rediscover it via a live
// path that might have been remounted since then.
type sourceMountIdentity struct {
	id   syscall.Fsid
	from string
	on   string
}

func mountIdentity(st *syscall.Statfs_t) sourceMountIdentity {
	return sourceMountIdentity{
		id:   st.Fsid,
		from: statfsString(st.Mntfromname[:]),
		on:   statfsString(st.Mntonname[:]),
	}
}

func (h *SnapshotHandle) verifyLiveVolume(live string, device uint64, statErr error) error {
	switch {
	case statErr == nil:
		if device != h.sourceDeviceID {
			return errors.New("source is on a different volume")
		}
		return nil
	case os.IsNotExist(statErr):
		// Files deleted after the snapshot still belong in the backup.
		return nil
	case !errors.Is(statErr, syscall.EPERM) && !errors.Is(statErr, syscall.EACCES):
		return statErr
	}

	// Data Vault policy can deny lstat even to root while still allowing
	// statfs to identify the filesystem. A parent alone cannot disprove a
	// mount over the denied path. Conversely statfs follows a final symlink,
	// so also reject a link on another mount pointing back into this one.
	// These probes authorize only the existing, device-checked snapshot read.
	if h.sourceMount.id == (syscall.Fsid{}) || h.sourceMount.from == "" || h.sourceMount.on == "" {
		return fmt.Errorf("missing source mount identity: %w", statErr)
	}
	for _, path := range []string{live, filepath.Dir(live)} {
		var st syscall.Statfs_t
		if err := syscall.Statfs(path, &st); err != nil {
			return fmt.Errorf("lstat denied (%v), statfs %q: %w", statErr, path, err)
		}
		if statfsString(st.Fstypename[:]) != "apfs" || mountIdentity(&st) != h.sourceMount {
			return fmt.Errorf("different source mount at %q: %w", path, statErr)
		}
	}
	return nil
}
