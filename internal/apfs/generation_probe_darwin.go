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

// Request the identity and generation together. Failed or partial reads veto reuse.
typedef struct {
    uint64_t device, inode;
    uint32_t generation;
} gen_sample;
static gen_sample sample_generation(const char *p) {
#if defined(ATTR_CMN_GEN_COUNT) && defined(FSOPT_NOFOLLOW_ANY)
    struct attrlist a = {0};
    struct __attribute__((packed,aligned(4))) {
        uint32_t length;
        attribute_set_t returned;
        dev_t device;
        uint32_t generation;
        uint64_t inode;
    } b = {0};
    a.bitmapcount = ATTR_BIT_MAP_COUNT;
    a.commonattr = ATTR_CMN_RETURNED_ATTRS | ATTR_CMN_DEVID | ATTR_CMN_GEN_COUNT | ATTR_CMN_FILEID;
    if (getattrlist(p, &a, &b, sizeof(b), FSOPT_NOFOLLOW_ANY | FSOPT_NOFOLLOW | FSOPT_ATTR_CMN_EXTENDED) != 0 ||
        b.length != sizeof(b) || (b.returned.commonattr & a.commonattr) != a.commonattr || !b.inode) return (gen_sample){0};
    return (gen_sample){(uint64_t)b.device, b.inode, b.generation};
#else
    return (gen_sample){0};
#endif
}

static gen_sample sample_owner(const char *p, uint64_t *sid) {
#if defined(ATTR_CMN_GEN_COUNT) && defined(FSOPT_NOFOLLOW_ANY) && defined(ATTR_CMNEXT_CLONEID)
    struct attrlist a = {0};
    struct __attribute__((packed,aligned(4))) {
        uint32_t length;
        attribute_set_t returned;
        dev_t device;
        uint32_t generation;
        uint64_t inode, stream;
    } b = {0};
    a.bitmapcount = ATTR_BIT_MAP_COUNT;
    a.commonattr = ATTR_CMN_RETURNED_ATTRS | ATTR_CMN_DEVID | ATTR_CMN_GEN_COUNT | ATTR_CMN_FILEID;
    a.forkattr = ATTR_CMNEXT_CLONEID;
    if (getattrlist(p, &a, &b, sizeof(b), FSOPT_NOFOLLOW_ANY | FSOPT_NOFOLLOW | FSOPT_ATTR_CMN_EXTENDED) != 0 ||
        b.length != sizeof(b) || (b.returned.commonattr & a.commonattr) != a.commonattr || !b.inode || !(b.returned.forkattr & ATTR_CMNEXT_CLONEID)) return (gen_sample){0};
    *sid=b.stream;
    return (gen_sample){(uint64_t)b.device, b.inode, b.generation};
#else
    return (gen_sample){0};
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
import (
	"strings"
	"unsafe"
)

// Probe only; equality is deliberately not used to authorize content reuse.
func snapshotGenerationProbe(s *SnapshotFS, name string) (uint32, uint64) {
	p, err := s.MetadataPath(name)
	if err != nil {
		return 0, 0
	}
	cp := C.CString(p)
	defer C.free(unsafe.Pointer(cp))
	return uint32(C.file_generation(cp)), uint64(C.directory_generation(cp))
}

func sampleGeneration(path string) generationSample {
	if strings.IndexByte(path, 0) >= 0 {
		return generationSample{}
	}
	p := C.CString(path)
	defer C.free(unsafe.Pointer(p))
	s := C.sample_generation(p)
	return generationSample{uint64(s.device), uint64(s.inode), uint32(s.generation)}
}

func sampleOwner(path string) (generationSample,uint64) {
    if strings.IndexByte(path,0)>=0 {return generationSample{},0}
    p:=C.CString(path)
    defer C.free(unsafe.Pointer(p))
    var sid C.uint64_t
    s:=C.sample_owner(p,&sid)
    if s.inode==0 {return sampleGeneration(path),0}
    return generationSample{uint64(s.device), uint64(s.inode), uint32(s.generation)},uint64(sid)
}
