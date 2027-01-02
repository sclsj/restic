//go:build darwin && arm64 && cgo

package main

/*
#include <fcntl.h>
#include <unistd.h>
#include <stdint.h>

// Refuse holes, unreported offsets, unsupported flags and excessively fragmented files.
static int same_dense(int a, int b, int64_t size) {
    if (size <= 0 || lseek(a, 0, SEEK_HOLE) != size || lseek(b, 0, SEEK_HOLE) != size) return 0;
    int64_t pos = 0;
    for (int i=0; i<4096 && pos<size; i++) {
        struct log2phys x={0}, y={0};
        x.l2p_devoffset=y.l2p_devoffset=pos;
        x.l2p_contigbytes=y.l2p_contigbytes=size-pos;
        if (fcntl(a,F_LOG2PHYS_EXT,&x)<0 || fcntl(b,F_LOG2PHYS_EXT,&y)<0) return 0;
        if (x.l2p_flags || y.l2p_flags || x.l2p_devoffset<=0 || x.l2p_devoffset!=y.l2p_devoffset ||
            x.l2p_contigbytes<=0 || y.l2p_contigbytes<=0) return 0;
        int64_t step=x.l2p_contigbytes<y.l2p_contigbytes?x.l2p_contigbytes:y.l2p_contigbytes;
        if (step>=size-pos) return 1;
        pos+=step;
    }
    return 0;
}
*/
import "C"

import (
	"syscall"

	"github.com/restic/restic/internal/apfs"
	"github.com/restic/restic/internal/fs"
)

func (s *indexedCLI) accessMatch(name string, ino uint64, size int64) bool {
	a, b := s.prior, s.src
	if a == nil || b == nil || a.UUID == b.UUID || a.VolumePath != b.VolumePath || a.DeviceID() == b.DeviceID() || size <= 0 {
		return false
	}
	open := func(h *apfs.SnapshotHandle) (int, syscall.Stat_t) {
		var st syscall.Stat_t
		src := apfs.NewSnapshotFS(fs.NewLocal(), h)
		p, err := src.MetadataPath(name)
		if err != nil {
			return -1, st
		}
		fd, err := syscall.Open(p, int(C.O_EVTONLY)|syscall.O_CLOEXEC|syscall.O_NONBLOCK|int(C.O_NOFOLLOW_ANY), 0)
		if err != nil {
			return -1, st
		}
		if syscall.Fstat(fd, &st) != nil || st.Ino != ino || st.Size != size || uint64(st.Dev) != h.DeviceID() || st.Flags != 0 || st.Mode&syscall.S_IFMT != syscall.S_IFREG || st.Nlink != 1 {
			syscall.Close(fd)
			return -1, st
		}
		return fd, st
	}
	left, x := open(a)
	if left < 0 {
		return false
	}
	defer syscall.Close(left)
	right, y := open(b)
	if right < 0 {
		return false
	}
	defer syscall.Close(right)
	return x.Atimespec != y.Atimespec && x.Mode == y.Mode && x.Ctimespec == y.Ctimespec && x.Mtimespec == y.Mtimespec && x.Birthtimespec == y.Birthtimespec && x.Uid == y.Uid && x.Gid == y.Gid && C.same_dense(C.int(left), C.int(right), C.int64_t(size)) == 1
}
