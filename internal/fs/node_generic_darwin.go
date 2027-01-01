//go:build darwin && cgo

package fs

/*
#include <sys/stat.h>
#include <sys/acl.h>
#include <sys/attr.h>
#include <unistd.h>
#include <stdlib.h>
#include <errno.h>
#include <string.h>

static int metadata_read(const char *path, unsigned int *flags, long long *births, long long *birthn, char **text) {
    struct stat st;
    if (lstat(path, &st) != 0) return errno;
    *flags = st.st_flags;
    *births = st.st_birthtimespec.tv_sec;
    *birthn = st.st_birthtimespec.tv_nsec;
    acl_t acl = acl_get_link_np(path, ACL_TYPE_EXTENDED);
    if (!acl) {
        // Darwin reports ENOENT when no extended ACL exists. Recheck the object.
        int err = errno;
        if (err == ENOENT) {
            struct stat now;
            if (lstat(path, &now) == 0 && st.st_dev == now.st_dev && st.st_ino == now.st_ino) return 0;
        }
        return err;
    }
    *text = acl_to_text(acl, NULL);
    int err = *text ? 0 : errno;
    acl_free(acl);
    return err;
}

// Never use chmod on a link. The destination may be dangling, or outside
// the restore tree. Verify both the link identity and the effective mode.
static int metadata_link_mode(const char *path, unsigned int mode) {
    struct stat before, after;
    if (lstat(path, &before) != 0) return errno;
    if (!S_ISLNK(before.st_mode)) return EINVAL;
    if ((before.st_mode & 07777) == mode) return 0;
    if (lchmod(path, (mode_t)mode) != 0) return errno;
    if (lstat(path, &after) != 0) return errno;
    if (!S_ISLNK(after.st_mode) || before.st_dev != after.st_dev || before.st_ino != after.st_ino) return ESTALE;
    return (after.st_mode & 07777) == mode ? 0 : ENOTSUP;
}

static int metadata_birth(const char *path, long long sec, long long nsec) {
    struct attrlist attrs = {0};
    attrs.bitmapcount = ATTR_BIT_MAP_COUNT;
    attrs.commonattr = ATTR_CMN_CRTIME;
    struct timespec ts = {.tv_sec = sec, .tv_nsec = nsec};
    if (setattrlist(path, &attrs, &ts, sizeof(ts), FSOPT_NOFOLLOW) != 0) return errno;
    return 0;
}

static int metadata_acl(const char *path, const char *text) {
    // Do not set an ACL on an object with an already identical ACL. In
    // particular APFS symlinks reject setting an empty ACL.
    acl_t current = acl_get_link_np(path, ACL_TYPE_EXTENDED);
    if (!current) {
        if (errno == ENOENT && !*text) return 0;
    } else {
        char *current_text = acl_to_text(current, NULL);
        int equal = current_text && strcmp(current_text, text) == 0;
        if (current_text) acl_free(current_text);
        acl_free(current);
        if (equal) return 0;
    }
    acl_t acl = *text ? acl_from_text(text) : acl_init(0);
    if (!acl) return errno;
    int err = acl_set_link_np(path, ACL_TYPE_EXTENDED, acl) == 0 ? 0 : errno;
    acl_free(acl);
    return err;
}

static int metadata_flags(const char *path, unsigned int flags) {
    struct stat st;
    if (lstat(path, &st) != 0) return errno;
    if (st.st_flags == flags) return 0;
    // These describe storage/security state, not ordinary user flags.
    // Never fabricate that state on a restored inode.
    const unsigned int state = UF_COMPRESSED | UF_DATAVAULT |
        SF_FIRMLINK | SF_RESTRICTED | SF_SYNTHETIC;
    if ((st.st_flags ^ flags) & state) return ENOTSUP;
    if (lchflags(path, flags) != 0) return errno;
    // chflags may preserve protected bits instead of reporting an error.
    if (lstat(path, &st) != 0) return errno;
    return st.st_flags == flags ? 0 : ENOTSUP;
}
*/
import "C"

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"syscall"
	"unsafe"

	"github.com/restic/restic/internal/data"
)

// Pointer presence differentiates older snapshots from snapshots that captured
// an explicitly empty ACL or zero flags.
type darwinFileMetadata struct {
	Flags uint32 `json:"flags"`
	BirthSec int64 `json:"birth_sec"`
	BirthNsec int64 `json:"birth_nsec"`
	ACL string `json:"acl"`
}

func nodeFillGenericAttributes(node *data.Node, path string, _ *ExtendedFileInfo) error {
	cpath := C.CString(path)
	defer C.free(unsafe.Pointer(cpath))
	var flags C.uint
	var sec, nsec C.longlong
	var acl *C.char
	err := C.metadata_read(cpath, &flags, &sec, &nsec, &acl)
	if acl != nil { defer C.acl_free(unsafe.Pointer(acl)) }
	// Unsupported filesystem ACLs are not the same as absent ACLs.
	if err != 0 { return fmt.Errorf("read Darwin metadata for %q: %w", path, syscall.Errno(err)) }
	m := darwinFileMetadata{Flags: uint32(flags), BirthSec: int64(sec), BirthNsec: int64(nsec)}
	if acl != nil { m.ACL = C.GoString(acl) }
	raw, errGo := json.Marshal(m)
	if errGo != nil { return errGo }
	if node.GenericAttributes == nil { node.GenericAttributes = make(map[data.GenericAttributeType]json.RawMessage) }
	node.GenericAttributes[data.TypeDarwinFileMetadata] = raw
	return nil
}

func nodeRestoreGenericAttributes(node *data.Node, _ string, warn func(msg string)) error {
	for attr := range node.GenericAttributes {
		if attr != data.TypeDarwinFileMetadata { data.HandleUnknownGenericAttributesFound([]data.GenericAttributeType{attr}, warn) }
	}
	return nil
}

func nodeRestoreFinalAttributes(node *data.Node, path string) error {
	raw, ok := node.GenericAttributes[data.TypeDarwinFileMetadata]
	if !ok { return nil }
	var m darwinFileMetadata
	if err := json.Unmarshal(raw, &m); err != nil { return fmt.Errorf("decode Darwin metadata: %w", err) }
	if m.BirthNsec < 0 || m.BirthNsec >= 1e9 || strings.ContainsRune(m.ACL, 0) { return fmt.Errorf("invalid Darwin metadata") }
	cpath := C.CString(path)
	defer C.free(unsafe.Pointer(cpath))
	// symlink(2) used the restore process's umask. Apply the archived
	// Darwin mode before the ACL and any restrictive flags.
	if node.Type == data.NodeTypeSymlink {
		mode := C.uint(node.Mode.Perm())
		if node.Mode&os.ModeSetuid != 0 {
			mode |= 04000
		}
		if node.Mode&os.ModeSetgid != 0 {
			mode |= 02000
		}
		if node.Mode&os.ModeSticky != 0 {
			mode |= 01000
		}
		if e := C.metadata_link_mode(cpath, mode); e != 0 {
			return fmt.Errorf("restore Darwin symlink mode %q: %w", path, syscall.Errno(e))
		}
	}
	if e := C.metadata_birth(cpath, C.longlong(m.BirthSec), C.longlong(m.BirthNsec)); e != 0 { return fmt.Errorf("restore birthtime %q: %w", path, syscall.Errno(e)) }
	acl := C.CString(m.ACL)
	defer C.free(unsafe.Pointer(acl))
	if e := C.metadata_acl(cpath, acl); e != 0 { return fmt.Errorf("restore ACL %q: %w", path, syscall.Errno(e)) }
	// Enabling immutable or append-only flags on the first hardlink would
	// prevent the restorer from completing subsequent alias creation.
	// Refuse those flags rather than silently claim successful preservation.
	if node.Links > 1 && m.Flags & 0x00160006 != 0 { return fmt.Errorf("cannot safely restore restrictive flags on hardlinked file %q", path) }
	if e := C.metadata_flags(cpath, C.uint(m.Flags)); e != 0 { return fmt.Errorf("restore flags %q (requested %#x; possible unsupported storage/security flags): %w", path, m.Flags, syscall.Errno(e)) }
	return nil
}
