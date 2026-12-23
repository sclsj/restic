//go:build darwin && arm64 && cgo

package apfs

/*
#include <sys/types.h>
#include <sys/fsgetpath.h>
#include <stddef.h>
#include <stdint.h>
#include <errno.h>
#include <stdlib.h>
#include <string.h>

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
static int native_path(int32_t a, int32_t b, uint64_t id, char *buf, size_t n) {
    fsid_t fs = {{a,b}};
    ssize_t len = fsgetpath(buf, n, &fs, id);
    if (len < 0) return errno ? errno : EIO;
    if (!len || (size_t)len > n || !memchr(buf, 0, (size_t)len)) return EIO;
    return 0;
}
static int native_next_link(const char *root, uint64_t *id) {
    if (fsctl(root, 0xc0084a0aUL, id, 0) != 0) return errno ? errno : EIO;
    return 0;
}
*/
import "C"

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

// NativeSupported is the backup gate. Inspection-only builds cannot
// authorize content or directory reuse through this entry point.
func NativeSupported() error {
	return checkNativeBuild(false)
}

func checkNativeBuild(inspectOnly bool) error {
	build, err := syscall.Sysctl("kern.osversion")
	if err != nil {
		return err
	}
	if !nativeBuildAllowed(build, inspectOnly) {
		return fmt.Errorf("untested native APFS ABI on build %q", build)
	}
	return nil
}

func nativeView(h *SnapshotHandle) (syscall.Fsid, error) {
	var live, st syscall.Statfs_t
	var pinned, atPath syscall.Stat_t
	if h.VolumePath != DefaultDataVolume || h.pinFD < 0 || h.deviceID == 0 || h.sourceDeviceID == 0 {
		return st.Fsid, fmt.Errorf("missing native source identity")
	}
	if err := syscall.Statfs(h.VolumePath, &live); err != nil {
		return st.Fsid, err
	}
	if mountIdentity(&live) != h.sourceMount || h.sourceMount.on != DefaultDataVolume || !strings.HasPrefix(h.sourceMount.from, "/dev/") || statfsString(live.Fstypename[:]) != "apfs" {
		return st.Fsid, fmt.Errorf("APFS volume changed")
	}
	if err := syscall.Fstatfs(h.pinFD, &st); err != nil {
		return st.Fsid, err
	}
	if err := verifySnapshotMount(st, h.MountPoint, h.Name, h.sourceMount.from); err != nil {
		return st.Fsid, err
	}
	if err := syscall.Fstat(h.pinFD, &pinned); err != nil {
		return st.Fsid, err
	}
	if err := syscall.Lstat(h.MountPoint, &atPath); err != nil {
		return st.Fsid, err
	}
	if st.Fsid == (syscall.Fsid{}) || pinned.Dev != atPath.Dev || pinned.Ino != atPath.Ino || uint64(pinned.Dev) != h.deviceID || h.sourceDeviceID == h.deviceID {
		return st.Fsid, fmt.Errorf("native snapshot mount changed")
	}
	return st.Fsid, nil
}

func NativeXID(ctx context.Context, h *SnapshotHandle) (uint64, error) {
	if err := NativeSupported(); err != nil {
		return 0, err
	}
	if _, err := nativeView(h); err != nil {
		return 0, err
	}
	raw, err := snapshotInventory(ctx, h.VolumePath)
	if err != nil {
		return 0, err
	}
	if _, err = parseSnapshotUUIDs(raw); err != nil {
		return 0, err
	}
	_, xid, err := nativeXIDs(raw, nil, h)
	return xid, err
}

func resolveNative(fs syscall.Fsid, h *SnapshotHandle, link, id uint64) (nativeName, uint64, error) {
	var buf [4096]C.char
	if rc := C.native_path(C.int32_t(fs.Val[0]), C.int32_t(fs.Val[1]), C.uint64_t(link), &buf[0], C.size_t(len(buf))); rc != 0 {
		return nativeName{}, 0, syscall.Errno(rc)
	}
	p := C.GoString(&buf[0])
	if filepath.Clean(p) != p || (p != h.MountPoint && !strings.HasPrefix(p, h.MountPoint+"/")) {
		return nativeName{}, 0, fmt.Errorf("native path escapes snapshot")
	}
	var st syscall.Stat_t
	if err := syscall.Lstat(p, &st); err != nil {
		return nativeName{}, 0, err
	}
	// Monterey maps the APFS private bookkeeping directory (3) onto root (2).
	if uint64(st.Dev) != h.deviceID || (st.Ino != id && !(id == 3 && st.Ino == 2 && p == h.MountPoint)) {
		return nativeName{}, 0, fmt.Errorf("native path identity mismatch")
	}
	n := nativeName{path: h.VolumePath + strings.TrimPrefix(p, h.MountPoint), dir: st.Mode&syscall.S_IFMT == syscall.S_IFDIR}
	if n.dir {
		return n, 1, nil
	}
	if st.Nlink < 1 || (st.Nlink > 1 && st.Mode&syscall.S_IFMT != syscall.S_IFREG) {
		return nativeName{}, 0, fmt.Errorf("unsupported native link type")
	}
	return n, uint64(st.Nlink), nil
}

func lookupNative(ctx context.Context, fs syscall.Fsid, h *SnapshotHandle, id uint64) ([]nativeName, error) {
	primary, count, err := resolveNative(fs, h, id, id)
	if errors.Is(err, syscall.ENOENT) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if count == 1 {
		return []nativeName{primary}, nil
	}
	mount := C.CString(h.MountPoint)
	defer C.free(unsafe.Pointer(mount))
	return nativeAliases(ctx, primary, count, func(prev uint64) (uint64, nativeName, error) {
		next := C.uint64_t(prev)
		if rc := C.native_next_link(mount, &next); rc != 0 {
			return 0, nativeName{}, syscall.Errno(rc)
		}
		if next == 0 {
			return 0, nativeName{}, nil
		}
		n, links, err := resolveNative(fs, h, uint64(next), id)
		if err != nil {
			return 0, nativeName{}, err
		}
		if count != links {
			return 0, nativeName{}, fmt.Errorf("inconsistent alias count")
		}
		return uint64(next), n, nil
	}, id)
}

// CompareNative enumerates the entire volume. Callers must gate subtree
// reuse on the published baseline, selection dependencies and mount coverage.
func CompareNative(ctx context.Context, old, new *SnapshotHandle, a, b uint64, markers bool) (*NativePlan, error) {
	if err := NativeSupported(); err != nil {
		return nil, err
	}
	return compareNativeViews(ctx, old, new, a, b, markers)
}

// Both callers gate the ABI before entering. InspectNative returns only
// aggregate statistics and never exports the internal plan for a backup.
func compareNativeViews(ctx context.Context, old, new *SnapshotHandle, a, b uint64, markers bool) (*NativePlan, error) {
	if old.sourceMount != new.sourceMount || old.DeviceID() == new.DeviceID() {
		return nil, fmt.Errorf("invalid native snapshot mounts")
	}
	views := [2]*SnapshotHandle{old, new}
	var fs [2]syscall.Fsid
	check := func() error {
		for i, h := range views {
			id, err := nativeView(h)
			if err != nil {
				return err
			}
			if fs[i] != (syscall.Fsid{}) && fs[i] != id {
				return fmt.Errorf("snapshot FSID changed")
			}
			fs[i] = id
		}
		raw, err := snapshotInventory(ctx, new.VolumePath)
		if err != nil {
			return err
		}
		if _, err = parseSnapshotUUIDs(raw); err != nil {
			return err
		}
		x, y, err := nativeXIDs(raw, old, new)
		if err != nil {
			return err
		}
		if x != a || y != b || fs[0] == fs[1] {
			return fmt.Errorf("native snapshot identity changed")
		}
		return nil
	}
	if err := check(); err != nil {
		return nil, err
	}
	root := C.CString(new.VolumePath)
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
	result, err := buildNativePlan(ctx, a, b, page, func(ctx context.Context, side int, id uint64) ([]nativeName, error) {
		return lookupNative(ctx, fs[side], views[side], id)
	}, markers)
	if err != nil {
		return nil, err
	}
	if err := check(); err != nil {
		return nil, err
	}
	return result, nil
}

// InspectNative only borrows existing mounts. Never use SnapshotHandle.Cleanup
// on these handles, since it would unmount a snapshot owned by another caller.
func InspectNative(ctx context.Context, older, newer string) (NativeDiffStats, error) {
	var empty NativeDiffStats
	if err := checkNativeBuild(true); err != nil {
		return empty, err
	}
	var live syscall.Statfs_t
	var src syscall.Stat_t
	if err := syscall.Statfs(DefaultDataVolume, &live); err != nil {
		return empty, err
	}
	if err := syscall.Stat(DefaultDataVolume, &src); err != nil {
		return empty, err
	}
	raw, err := snapshotInventory(ctx, DefaultDataVolume)
	if err != nil {
		return empty, err
	}
	uuids, err := parseSnapshotUUIDs(raw)
	if err != nil {
		return empty, err
	}
	var views [2]*SnapshotHandle
	for i, p := range []string{older, newer} {
		root, err := filepath.EvalSymlinks(p)
		if err != nil {
			return empty, err
		}
		fd, err := syscall.Open(root, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC|syscall.O_NOFOLLOW, 0)
		if err != nil {
			return empty, err
		}
		defer syscall.Close(fd)
		var st syscall.Statfs_t
		var ino syscall.Stat_t
		if err = syscall.Fstatfs(fd, &st); err != nil {
			return empty, err
		}
		if err = syscall.Fstat(fd, &ino); err != nil {
			return empty, err
		}
		name, _, ok := strings.Cut(statfsString(st.Mntfromname[:]), "@")
		if !ok || uuids[name] == "" || !strings.HasPrefix(name, SnapshotPrefix) {
			return empty, fmt.Errorf("%s is not an existing Data snapshot", p)
		}
		views[i] = &SnapshotHandle{Name: name, UUID: uuids[name], VolumePath: DefaultDataVolume, MountPoint: root, pinFD: fd, deviceID: uint64(ino.Dev), sourceDeviceID: uint64(src.Dev), sourceMount: mountIdentity(&live)}
	}
	a, b, err := nativeXIDs(raw, views[0], views[1])
	if err != nil {
		return empty, err
	}
	result, err := compareNativeViews(ctx, views[0], views[1], a, b, false)
	if err != nil {
		return empty, err
	}
	return result.Stats, nil
}
