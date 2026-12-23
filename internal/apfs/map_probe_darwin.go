//go:build darwin && arm64 && cgo && mapcoverage

package apfs

/*
#include <sys/attr.h>
#include <unistd.h>
#include <stdint.h>
#include <stdlib.h>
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

import "unsafe"

// One pair per test process. Populated only by the instrumentation overlay.
var ProbeIDs = make(map[uint64]bool)

func ProbeClone(p string) uint64 {
   cp:=C.CString(p)
   defer C.free(unsafe.Pointer(cp))
   return uint64(C.clone_number(cp))
}

func ProbeGen(p string) uint32 {
   cp:=C.CString(p)
   defer C.free(unsafe.Pointer(cp))
   return uint32(C.map_generation(cp))
}
