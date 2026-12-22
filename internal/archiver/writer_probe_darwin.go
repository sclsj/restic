//go:build darwin && cgo && writerprobe

package archiver

/*
#include <libproc.h>
#include <sys/proc_info.h>
#include <sys/stat.h>
#include <sys/fcntl.h>
#include <unistd.h>

// Read object identities only, restricted to the synthetic test process.
static int sample_writers(uint32_t dev, uint64_t *out, int cap) {
    struct proc_fdinfo fds[2048];
    int size = proc_pidinfo(getpid(), PROC_PIDLISTFDS, 0, fds, sizeof(fds));
    if (size<=0 || size>=sizeof(fds) || size%sizeof(fds[0])) return -1;
    int n=0;
    for(int i=0;i<size/sizeof(fds[0]);i++){
        if(fds[i].proc_fdtype!=PROX_FDTYPE_VNODE) continue;
        struct vnode_fdinfo info;
        if(proc_pidfdinfo(getpid(),fds[i].proc_fd,PROC_PIDFDVNODEINFO,&info,sizeof(info))!=sizeof(info)) return -1;
        const struct vinfo_stat *s=&info.pvi.vi_stat;
        if(s->vst_dev!=dev || !S_ISREG(s->vst_mode) || !(info.pfi.fi_openflags & FWRITE)) continue;
        if(n==cap || !s->vst_ino) return -1;
        out[n++]=s->vst_ino;
    }
    return n;
}
*/
import "C"

func sampleWriterInodes(device uint32) (map[uint64]bool, bool) {
	var ids [2048]C.uint64_t
	n := int(C.sample_writers(C.uint32_t(device), &ids[0], C.int(len(ids))))
	if n < 0 {
		return nil, false
	}
	seen := map[uint64]bool{}
	for _, id := range ids[:n] {
		seen[uint64(id)] = true
	}
	return seen, true
}
