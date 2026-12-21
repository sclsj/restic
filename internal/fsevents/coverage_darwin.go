//go:build darwin

package fsevents

import (
	"fmt"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

func mountedFilesystems() ([]syscall.Statfs_t, error) {
	n, err := syscall.Getfsstat(nil, unix.MNT_NOWAIT)
	if err != nil || n <= 0 {
		return nil, fmt.Errorf("cannot enumerate mounts: %v", err)
	}
	buf := make([]syscall.Statfs_t, n+64)
	n, err = syscall.Getfsstat(buf, unix.MNT_NOWAIT)
	if err != nil || n <= 0 || n >= len(buf) {
		return nil, fmt.Errorf("unstable mount table: %v", err)
	}
	return buf[:n], nil
}

func mountPaths(buf []syscall.Statfs_t, source syscall.Statfs_t) []mountCoverage {
	mounts := make([]mountCoverage, 0, len(buf))
	for _, entry := range buf {
		mounts = append(mounts, mountCoverage{path: mountString(entry.Mntonname[:]), sameDevice: entry.Fsid == source.Fsid})
	}
	return mounts
}

func InspectDataVolume() (*DataCoverage, error) {
	var source syscall.Statfs_t
	if err := syscall.Statfs(apfsDataVolumePrefix, &source); err != nil {
		return nil, err
	}
	if mountString(source.Fstypename[:]) != "apfs" || mountString(source.Mntonname[:]) != apfsDataVolumePrefix || source.Fsid == (syscall.Fsid{}) {
		return nil, fmt.Errorf("expected the APFS Data volume root")
	}
	buf, err := mountedFilesystems()
	if err != nil {
		return nil, err
	}
	return newDataCoverage(mountPaths(buf, source))
}

// ValidateSourceCoverage rejects targets spanning different mounted
// filesystems. This is a conservative snapshot of mount topology, not proof
// of future topology: mount/unmount events separately invalidate history.
func ValidateSourceCoverage(targets []string) error {
	if len(targets) == 0 {
		return fmt.Errorf("no targets")
	}
	buf, err := mountedFilesystems()
	if err != nil {
		return err
	}
	for _, target := range targets {
		real, err := filepath.EvalSymlinks(target)
		if err != nil {
			return err
		}
		var source syscall.Statfs_t
		if err := syscall.Statfs(real, &source); err != nil {
			return err
		}
		mounts := mountPaths(buf, source)
		if err := rejectNestedMounts(real, mounts); err != nil {
			return err
		}
	}
	return nil
}

func mountString(s []int8) string {
	b := make([]byte, 0, len(s))
	for _, c := range s {
		if c == 0 {
			return string(b)
		}
		b = append(b, byte(c))
	}
	return "" // truncated mount names cannot establish coverage
}
