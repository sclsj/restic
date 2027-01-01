//go:build darwin && arm64 && cgo

package apfs

/*
#include <dlfcn.h>
#include <stdint.h>
#include <stdlib.h>

typedef int (*prepare_fn)(const char*,const void*,const void*,const void*,void**);
typedef int (*read_fn)(void*,void*,size_t,size_t*);
typedef void (*finish_fn)(void*);
typedef struct { void *lib, *ctx; read_fn read; finish_fn finish; } replica;
static int rep_start(replica *p, const char *dev, const void *a, const void *b) {
    p->lib=dlopen("/System/Library/PrivateFrameworks/APFS.framework/Versions/A/APFS",RTLD_LOCAL|RTLD_NOW);
    if (!p->lib) return -1;
    prepare_fn start=(prepare_fn)dlsym(p->lib,"APFSStreamCreatePrepare");
    p->read=(read_fn)dlsym(p->lib,"APFSStreamCreateRead");
    p->finish=(finish_fn)dlsym(p->lib,"APFSStreamCreateFinish");
    if (!start || !p->read || !p->finish) return -2;
    int rc=start(dev,a,b,NULL,&p->ctx);
    if (rc) { p->ctx=NULL; return rc; }
    return p->ctx ? 0 : -3;
}
static int rep_read(replica *p, void *buf, size_t n, size_t *got) {
    return p->read(p->ctx,buf,n,got);
}
static void rep_close(replica *p) {
    if(p->ctx) p->finish(p->ctx);
    if(p->lib) dlclose(p->lib);
}
*/
import "C"

import (
	"bufio"
	"context"
	"encoding/hex"
	"fmt"
	"io"
	"strings"
	"syscall"
	"unsafe"
)

type replicationReader struct{ p C.replica }

func (r *replicationReader) Read(dst []byte) (int, error) {
	if len(dst) == 0 {
		return 0, nil
	}
	var got C.size_t
	rc := C.rep_read(&r.p, unsafe.Pointer(&dst[0]), C.size_t(len(dst)), &got)
	if rc != 0 || uint64(got) > uint64(len(dst)) {
		return 0, fmt.Errorf("APFS read status %d", rc)
	}
	if got == 0 {
		return 0, io.EOF
	}
	return int(got), nil
}

func CompareReplication(ctx context.Context, old, current *SnapshotHandle) (*ReplicationChanges, error) {
	pair := nativePair
	if ctx.Value(receiptKey{}) != nil && old != nil && strings.HasPrefix(old.VolumePath, "/Volumes/") {
		pair = pinnedVolumePair
	}
	return compareReplicationWithPair(ctx, old, current, pair)
}

type replicationPairValidator func(context.Context, *SnapshotHandle, *SnapshotHandle) (uint64, uint64, error)

func compareReplicationWithPair(ctx context.Context, old, current *SnapshotHandle, nativePair replicationPairValidator) (*ReplicationChanges, error) {
	build, e := syscall.Sysctl("kern.osversion")
	if e != nil || (build != "21G651" && build != "24H241" && build != "25G342") {
		return nil, fmt.Errorf("untested APFS stream build %q", build)
	}
	x, y, e := nativePair(ctx, old, current)
	if e != nil {
		return nil, e
	}
	a, e := hex.DecodeString(strings.ReplaceAll(old.UUID, "-", ""))
	if e != nil || len(a) != 16 {
		return nil, fmt.Errorf("invalid old UUID")
	}
	b, e := hex.DecodeString(strings.ReplaceAll(current.UUID, "-", ""))
	if e != nil || len(b) != 16 {
		return nil, fmt.Errorf("invalid new UUID")
	}
	device := current.sourceMount.from
	if !strings.HasPrefix(device, "/dev/disk") || strings.IndexByte(device, 0) >= 0 {
		return nil, fmt.Errorf("unverified APFS device")
	}
	name := C.CString(device)
	defer C.free(unsafe.Pointer(name))
	var r replicationReader
	defer C.rep_close(&r.p)
	if rc := C.rep_start(&r.p, name, unsafe.Pointer(&a[0]), unsafe.Pointer(&b[0])); rc != 0 {
		return nil, fmt.Errorf("APFS prepare status %d", rc)
	}
	changes, e := decodeReplication(ctx, bufio.NewReaderSize(&r, 4<<20), [16]byte(a), [16]byte(b))
	if e != nil {
		return nil, e
	}
	xx, yy, e := nativePair(ctx, old, current)
	if e != nil || xx != x || yy != y {
		return nil, fmt.Errorf("source pair changed during replication: %v", e)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return changes, nil
}
