//go:build darwin && arm64 && cgo && mapcoverage

package apfs

/*
#include <sys/attr.h>
#include <unistd.h>
#include <stdint.h>
#include <stdlib.h>
// Read the identity and counter in a single no-follow request per endpoint.
static int generation_identity(const char *p, uint32_t *dev, uint64_t *ino, uint32_t *gen) {
    struct attrlist a = {0};
    struct __attribute__((packed,aligned(4))) {
        uint32_t length;
        attribute_set_t returned;
        uint32_t device, generation;
        uint64_t file;
    } b = {0};
    a.bitmapcount=ATTR_BIT_MAP_COUNT;
    a.commonattr=ATTR_CMN_RETURNED_ATTRS | ATTR_CMN_DEVID | ATTR_CMN_GEN_COUNT | ATTR_CMN_FILEID;
    if (getattrlist(p,&a,&b,sizeof(b),FSOPT_NOFOLLOW|FSOPT_ATTR_CMN_EXTENDED)!=0 || b.length!=sizeof(b) || (b.returned.commonattr & a.commonattr)!=a.commonattr || !b.file) return 0;
    *dev=b.device;
    *ino=b.file;
    *gen=b.generation;
    return 1;
}

static uint32_t map_generation(const char *p) {
    struct attrlist a = {0};
    struct __attribute__((packed,aligned(4))) { uint32_t length; attribute_set_t returned; uint32_t value; } b = {0};
    a.bitmapcount = ATTR_BIT_MAP_COUNT;
    a.commonattr = ATTR_CMN_RETURNED_ATTRS | ATTR_CMN_GEN_COUNT;
    if (getattrlist(p,&a,&b,sizeof(b),FSOPT_NOFOLLOW|FSOPT_ATTR_CMN_EXTENDED)!=0 || b.length!=sizeof(b) || !(b.returned.commonattr & ATTR_CMN_GEN_COUNT)) return 0;
    return b.value;
}
static uint64_t clone_number(const char *p) {
    struct attrlist a = {0};
    struct __attribute__((packed,aligned(4))) { uint32_t length; attribute_set_t returned; uint64_t value; } b = {0};
    a.bitmapcount = ATTR_BIT_MAP_COUNT;
    a.commonattr = ATTR_CMN_RETURNED_ATTRS;
    a.forkattr = ATTR_CMNEXT_CLONEID;
    if (getattrlist(p,&a,&b,sizeof(b),FSOPT_NOFOLLOW|FSOPT_ATTR_CMN_EXTENDED)!=0 || b.length!=sizeof(b) || !(b.returned.forkattr & ATTR_CMNEXT_CLONEID)) return 0;
    return b.value;
}
*/
import "C"

import (
	"context"
	"fmt"
	"github.com/restic/restic/internal/fsevents"
	"unsafe"
)

// One pair per test process. Populated only by the instrumentation overlay.
var ProbeIDs = make(map[uint64]bool)

func ProbeClone(p string) uint64 {
	cp := C.CString(p)
	defer C.free(unsafe.Pointer(cp))
	return uint64(C.clone_number(cp))
}

func ProbeGen(p string) uint32 {
	cp := C.CString(p)
	defer C.free(unsafe.Pointer(cp))
	return uint32(C.map_generation(cp))
}

var ProbeMissing []uint64
var ProbeAllowWalk bool

// Resolve observed IDs independently of the native diff and the fixture walk.
func ProbeResolve(ctx context.Context, h *SnapshotHandle, ids []uint64) ([]fsevents.DirtyEntry, error) {
	fs, err := nativeView(h)
	if err != nil {
		return nil, err
	}
	var result []fsevents.DirtyEntry
	for _, id := range ids {
		names, e := lookupNative(ctx, fs, h, id)
		if e != nil {
			return nil, e
		}
		if len(names) == 0 {
			if !ProbeAllowWalk {
				return nil, fmt.Errorf("writer without a visible name")
			}
			ProbeMissing = append(ProbeMissing, id)
			continue
		}
		for _, name := range names {
			result = append(result, fsevents.DirtyEntry{Path: name.path})
		}
	}
	return result, nil
}

// ProbeIdentity returns the live or frozen ID and generation with an explicit validity result.
func ProbeIdentity(path string) (device uint32, inode uint64, generation uint32, valid bool) {
	s := C.CString(path)
	defer C.free(unsafe.Pointer(s))
	var d, g C.uint32_t
	var i C.uint64_t
	ok := C.generation_identity(s, &d, &i, &g)
	return uint32(d), uint64(i), uint32(g), ok == 1
}
