//go:build darwin && arm64 && cgo

package main

import (
	"syscall"
	"time"

	"github.com/restic/restic/internal/apfs"
	"github.com/restic/restic/internal/archiver"
	"github.com/restic/restic/internal/data"
	"github.com/restic/restic/internal/fs"
	"golang.org/x/sys/unix"
)

// Called only on a verified frozen endpoint. The digest cannot cancel a stream or path mark.
func (s *indexedCLI) sameFrozenAttributes(name string, ino uint64, want [32]byte) bool {
	source := apfs.NewSnapshotFS(fs.NewLocal(), s.src)
	p, err := source.MetadataPath(name)
	if err != nil {
		return false
	}
	var st syscall.Stat_t
	if syscall.Lstat(p, &st) != nil || st.Mode&syscall.S_IFMT != syscall.S_IFREG || st.Nlink != 1 || st.Ino != ino || uint64(st.Dev) != s.src.DeviceID() || st.Flags != 0 || st.Size < 0 {
		return false
	}
	var names [4096]byte
	n, err := unix.Llistxattr(p, names[:])
	if err != nil || n <= 0 || n > len(names) || names[n-1] != 0 {
		return false
	}
	var storage [archiver.MaxWatchBytes + 1]byte
	var attrs [archiver.MaxWatchAttributes]data.ExtendedAttribute
	first, count, used := 0, 0, 0
	for i, c := range names[:n] {
		if c != 0 {
			continue
		}
		if first == i || count == len(attrs) {
			return false
		}
		key := string(names[first:i])
		if key == "com.apple.decmpfs" || key == "com.apple.ResourceFork" {
			return false
		}
		sz, err := unix.Lgetxattr(p, key, storage[used:])
		if err != nil || sz < 0 || sz > archiver.MaxWatchBytes-used {
			return false
		}
		attrs[count] = data.ExtendedAttribute{Name: key, Value: storage[used : used+sz]}
		used += sz
		count++
		first = i + 1
	}
	d, ok := archiver.WatchAttributeDigest(uint64(st.Size), time.Unix(st.Mtimespec.Unix()), time.Unix(st.Ctimespec.Unix()), st.Uid, st.Gid, attrs[:count])
	return ok && d == want
}
