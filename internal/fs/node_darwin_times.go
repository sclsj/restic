package fs

import (
	"golang.org/x/sys/unix"
	"github.com/restic/restic/internal/data"
)

func utimesNano(path string, atime, mtime int64, _ data.NodeType) error {
	return unix.UtimesNanoAt(unix.AT_FDCWD, path, []unix.Timespec{
		unix.NsecToTimespec(atime), unix.NsecToTimespec(mtime),
	}, unix.AT_SYMLINK_NOFOLLOW)
}
