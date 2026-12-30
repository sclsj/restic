//go:build darwin && arm64 && cgo

package apfs

/*
#include <sys/types.h>
#include <stddef.h>
#include <stdint.h>
#include <errno.h>
#include <stdlib.h>

extern int fsctl(const char *, unsigned long, void *, unsigned int);

struct native_diff_req {
    uint64_t earlier, later;
    uint32_t capacity, count;
    uint64_t *ids;
    uint8_t *kinds;
    uint64_t cursor;
};
_Static_assert(sizeof(struct native_diff_req) == 48 && offsetof(struct native_diff_req, cursor) == 40, "unexpected APFS diff ABI");

static int native_page(const char *root, uint64_t earlier, uint64_t later, uint64_t *cursor, uint32_t capacity, uint64_t *ids, uint8_t *kinds, uint32_t *count) {
    struct native_diff_req req = {earlier, later, capacity, 0, ids, kinds, *cursor};
    if (fsctl(root, 0xc0304a10UL, &req, 0) != 0) return errno ? errno : EIO;
    *count = req.count;
    *cursor = req.cursor;
    return 0;
}
*/
import "C"

import (
	"context"
	"fmt"
	"syscall"
	"unsafe"
)

// NativeSupported gates the private read-only request by architecture and exact OS build.
func NativeSupported() error {
	build, err := syscall.Sysctl("kern.osversion")
	if err != nil {
		return err
	}
	if !nativeBuildAllowed(build) {
		return fmt.Errorf("untested native APFS ABI on build %q", build)
	}
	return nil
}

// Both endpoints must identify the same verified live volume, distinct
// immutable mounts and two ordered snapshots from one current inventory.
func pinnedVolumePair(ctx context.Context, old, newer *SnapshotHandle) (uint64, uint64, error) {
	if old == nil || newer == nil || old.VolumePath == "" || old.VolumePath != newer.VolumePath || old.sourceMount != newer.sourceMount || old.sourceDeviceID == 0 || old.sourceDeviceID != newer.sourceDeviceID || old.DeviceID() == newer.DeviceID() {
		return 0, 0, fmt.Errorf("invalid native APFS snapshot pair")
	}
	if err := old.ValidateSource(ctx); err != nil {
		return 0, 0, err
	}
	if err := newer.ValidateSource(ctx); err != nil {
		return 0, 0, err
	}
	raw, err := snapshotInventory(ctx, newer.sourceMount.from)
	if err != nil {
		return 0, 0, err
	}
	if _, err = parseSnapshotUUIDs(raw); err != nil {
		return 0, 0, err
	}
	return nativeXIDs(raw, old, newer)
}

// Native diff and guarded stream comparisons remain restricted to Data.
func nativePair(ctx context.Context, old, newer *SnapshotHandle) (uint64, uint64, error) {
	if old == nil || newer == nil || old.VolumePath != DefaultDataVolume || newer.VolumePath != DefaultDataVolume {
		return 0, 0, fmt.Errorf("invalid native APFS snapshot pair")
	}
	return pinnedVolumePair(ctx, old, newer)
}

// CompareNative uses object IDs only. The archiver walks the selected tree so hard links, renames and unresolved names need no private path lookup.
func CompareNative(ctx context.Context, old, newer *SnapshotHandle) (*NativeChanges, error) {
	if err := NativeSupported(); err != nil {
		return nil, err
	}
	a, b, err := nativePair(ctx, old, newer)
	if err != nil {
		return nil, err
	}
	root := C.CString(DefaultDataVolume)
	defer C.free(unsafe.Pointer(root))
	page := func(cursor uint64) ([]nativeRecord, uint64, error) {
		var ids [nativeBatch]C.uint64_t
		var kinds [nativeBatch]C.uint8_t
		var count C.uint32_t
		next := C.uint64_t(cursor)
		rc := C.native_page(root, C.uint64_t(a), C.uint64_t(b), &next, nativeBatch, &ids[0], &kinds[0], &count)
		if rc != 0 {
			return nil, 0, syscall.Errno(rc)
		}
		if count > nativeBatch {
			return nil, 0, fmt.Errorf("oversized native page")
		}
		rows := make([]nativeRecord, count)
		for i := range rows {
			rows[i] = nativeRecord{uint64(ids[i]), byte(kinds[i])}
		}
		return rows, uint64(next), nil
	}
	changes, err := collectNative(ctx, page)
	if err != nil {
		return nil, err
	}
	x, y, err := nativePair(ctx, old, newer)
	if err != nil {
		return nil, err
	}
	if x != a || y != b {
		return nil, fmt.Errorf("APFS transaction identity changed")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return changes, nil
}
