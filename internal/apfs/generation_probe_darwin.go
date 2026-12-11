//go:build darwin && cgo

package apfs

/*
#include <sys/attr.h>
#include <unistd.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>

// Returned-attribute masks and explicit lengths prevent a missing attribute
// from being confused with a valid zero or with another attribute.
static uint32_t file_generation(const char *p) {
#ifdef ATTR_CMN_GEN_COUNT
    struct attrlist a = {0};
    struct __attribute__((packed,aligned(4))) {
        uint32_t length;
        attribute_set_t returned;
        uint32_t value;
    } b = {0};
    a.bitmapcount = ATTR_BIT_MAP_COUNT;
    a.commonattr = ATTR_CMN_RETURNED_ATTRS | ATTR_CMN_GEN_COUNT;
    if (getattrlist(p, &a, &b, sizeof(b), FSOPT_NOFOLLOW | FSOPT_ATTR_CMN_EXTENDED) != 0 ||
        b.length != sizeof(b) || !(b.returned.commonattr & ATTR_CMN_GEN_COUNT)) return 0;
    return b.value;
#else
    return 0;
#endif
}

static uint64_t directory_generation(const char *p) {
#ifdef ATTR_CMNEXT_RECURSIVE_GENCOUNT
    struct attrlist a = {0};
    struct __attribute__((packed,aligned(4))) {
        uint32_t length;
        attribute_set_t returned;
        uint64_t value;
    } b = {0};
    a.bitmapcount = ATTR_BIT_MAP_COUNT;
    a.commonattr = ATTR_CMN_RETURNED_ATTRS;
    a.forkattr = ATTR_CMNEXT_RECURSIVE_GENCOUNT;
    if (getattrlist(p, &a, &b, sizeof(b), FSOPT_NOFOLLOW | FSOPT_ATTR_CMN_EXTENDED) != 0 ||
        b.length != sizeof(b) || !(b.returned.forkattr & ATTR_CMNEXT_RECURSIVE_GENCOUNT)) return 0;
    return b.value;
#else
    return 0;
#endif
}
*/
import "C"
import "unsafe"

// Probe only; equality is deliberately not used to authorize content reuse.
func snapshotGenerationProbe(s *SnapshotFS,name string)(uint32,uint64){
	p,err:=s.MetadataPath(name)
	if err!=nil{return 0,0}
	cp:=C.CString(p)
	defer C.free(unsafe.Pointer(cp))
	return uint32(C.file_generation(cp)),uint64(C.directory_generation(cp))
}
