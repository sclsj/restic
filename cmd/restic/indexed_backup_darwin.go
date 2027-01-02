//go:build darwin && arm64 && cgo

package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"github.com/restic/restic/internal/apfs"
	"github.com/restic/restic/internal/archiver"
	"github.com/restic/restic/internal/fs"
	"github.com/restic/restic/internal/macos"
	"golang.org/x/sys/unix"
)

func init() { indexedPlatform = lockIndexedDarwin }

// Check both names against the kernel. Comparing prefixes alone would
// accept lookalike directories, symlinks and paths on other volumes.
func indexedDataDir(name string, volume unix.Stat_t) (uint64, error) {
	physical := indexedDataPath(name)
	clean, err := filepath.EvalSymlinks(name)
	if err != nil || physical == "" || clean != name {
		return 0, errors.New("indexed Data directory must be canonical")
	}
	var a, b unix.Stat_t
	if unix.Lstat(name, &a) != nil || unix.Lstat(physical, &b) != nil ||
		a.Dev != volume.Dev || b.Dev != a.Dev || a.Ino == 0 || a.Ino != b.Ino ||
		a.Mode&unix.S_IFMT != unix.S_IFDIR || b.Mode&unix.S_IFMT != unix.S_IFDIR {
		return 0, errors.New("indexed Data and firmlink identities disagree")
	}
	// The live system and Data volumes can report the same st_dev.
	// Verify the kernel mount for both names before relying on an inode.
	var mount, logical, backing unix.Statfs_t
	if unix.Statfs(apfs.DefaultDataVolume, &mount) != nil || unix.Statfs(name, &logical) != nil ||
		unix.Statfs(physical, &backing) != nil || mount.Fsid != logical.Fsid || mount.Fsid != backing.Fsid ||
		unix.ByteSliceToString(mount.Mntonname[:]) != apfs.DefaultDataVolume {
		return 0, errors.New("indexed directory is not on the Data mount")
	}
	if name == apfs.DefaultDataVolume {
		if a.Ino != 2 && a.Ino != 0x0fffffff00000002 {
			return 0, errors.New("unrecognized live Data root identity")
		}
		return a.Ino, nil
	}
	fd, err := unix.Open(physical, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return 0, err
	}
	defer unix.Close(fd)
	var buf [1024]byte
	_, _, errno := unix.Syscall(unix.SYS_FCNTL, uintptr(fd), unix.F_GETPATH, uintptr(unsafe.Pointer(&buf[0])))
	if errno != 0 || unix.Fstat(fd, &b) != nil || b.Dev != a.Dev || b.Ino != a.Ino ||
		indexedDataPath(unix.ByteSliceToString(buf[:])) != physical {
		return 0, errors.New("indexed Data directory spelling is ambiguous")
	}
	return a.Ino, nil
}

func lockIndexedDarwin(s *indexedCLI, dir string) error {
	build, err := syscall.Sysctl("kern.osversion")
	if err != nil || (build != "21G651" && build != "24H241" && build != "25G342") {
		return errors.New("unqualified macOS build for indexed replication")
	}
	s.scope += ":" + build
	data := s.volumePath == apfs.DefaultDataVolume
	var rootID, cacheID uint64
	var source unix.Stat_t
	if err := unix.Stat(s.volumePath, &source); err != nil {
		return err
	}
	cache := filepath.Dir(dir)
	if data {
		rootID, err = indexedDataDir(s.root, source)
		if err != nil {
			return err
		}
		var st unix.Stat_t
		if err := unix.Stat(cache, &st); err != nil {
			return err
		}
		if st.Dev == source.Dev {
			cacheID, err = indexedDataDir(cache, source)
			if err != nil {
				return err
			}
			if !s.dataBoundaryExcluded(indexedDataPath(cache)) {
				return errors.New("exclude the entire cache directory under the selected Data spelling")
			}
		}
		s.scope += fmt.Sprintf(":data-v1:%d:%d", rootID, cacheID)
	}
	s.checkMounts = func() error {
		if resolved, err := filepath.EvalSymlinks(s.root); err != nil || resolved != s.root {
			return errors.New("indexed source must be canonical")
		}
		if data {
			if id, err := indexedDataDir(s.root, source); err != nil || id != rootID {
				return errors.New("indexed Data source changed")
			}
			if cacheID != 0 {
				if id, err := indexedDataDir(cache, source); err != nil || id != cacheID {
					return errors.New("indexed Data cache changed")
				}
			}
			if s.src != nil {
				for name, id := range map[string]uint64{s.root: rootID, cache: cacheID} {
					if id == 0 {
						continue
					}
					// A live volume group can expose a synthetic inode for
					// its Data mount. The pinned standalone snapshot must
					// expose ROOT_DIR_INO_NUM. Never mask ordinary file IDs.
					if name == apfs.DefaultDataVolume && id == 0x0fffffff00000002 {
						id = 2
					}
					var st unix.Stat_t
					if unix.Lstat(s.src.ResolveSnapshotPath(name), &st) != nil ||
						uint64(st.Dev) != s.src.DeviceID() || st.Ino != id || st.Mode&unix.S_IFMT != unix.S_IFDIR {
						return fmt.Errorf("indexed Data snapshot directory identity mismatch (root=%t expected=%d frozen=%d)", name == s.root, id, st.Ino)
					}
				}
			}
		}
		n, err := unix.Getfsstat(nil, unix.MNT_NOWAIT)
		if err != nil {
			return err
		}
		mounts := make([]unix.Statfs_t, n+16)
		n, err = unix.Getfsstat(mounts, unix.MNT_NOWAIT)
		if err != nil || n >= len(mounts) {
			return errors.New("incomplete mount inventory")
		}
		found := false
		for _, m := range mounts[:n] {
			path := unix.ByteSliceToString(m.Mntonname[:])
			if len(path) >= len(m.Mntonname)-1 {
				return errors.New("truncated mount path")
			}
			if path == s.volumePath {
				var live unix.Statfs_t
				if found || unix.Statfs(path, &live) != nil || live.Fsid != m.Fsid || unix.ByteSliceToString(m.Fstypename[:]) != "apfs" {
					return errors.New("ambiguous indexed APFS mount")
				}
				found = true
				continue
			}
			if data {
				if !s.dataMountAllowed(path) {
					return fmt.Errorf("explicitly exclude nested Data mount %q or a parent", path)
				}
				continue
			}
			if strings.HasPrefix(strings.ToLower(path), strings.ToLower(s.volumePath)+"/") {
				return errors.New("nested mounts unsupported for indexed replication")
			}
		}
		if !found {
			return errors.New("indexed volume absent from mount inventory")
		}
		return nil
	}
	if err := s.checkMounts(); err != nil {
		return err
	}
	if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
		return err
	}
	fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(fd), dir)
	var info unix.Stat_t
	if unix.Fstat(fd, &info) != nil || (info.Dev == source.Dev) != (cacheID != 0) ||
		info.Mode&077 != 0 || int(info.Uid) != os.Geteuid() {
		_ = f.Close()
		return errors.New("indexed state must be private and on the validated cache volume")
	}
	if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = f.Close()
		return errors.New("cannot lock indexed state for exclusive use")
	}
	s.dir = f
	// The shared macOS filter treats an unreadable xattr as absent. Here
	// a failed lookup cannot authorize inherited selection or publication.
	s.checkTM = func(name string) bool {
		if s.excludeTM && macos.IsTimeMachineExcludedByName(name) {
			return true
		}
		source := apfs.NewSnapshotFS(fs.NewLocal(), s.src)
		p, err := source.MetadataPath(name)
		if err == nil && s.excludeCloud {
			var st unix.Stat_t
			err = unix.Lstat(p, &st)
			if err == nil && st.Flags&0x40000000 != 0 { // SF_DATALESS
				return true
			}
		}
		if err == nil && !s.excludeTM {
			return false
		}
		if err == nil {
			var n int
			n, err = unix.Lgetxattr(p, macos.TimeMachineExcludeXattr, nil)
			if errors.Is(err, unix.ENOATTR) {
				return false
			}
			if err == nil {
				return n > 0
			}
		}
		s.filterErr = err
		return false
	}
	s.policy.ForkMatches = s.sameFrozenFork
	s.policy.AttributesMatch = s.sameFrozenAttributes
	s.policy.AccessMatch = s.accessMatch
	s.policy.RefreshWatch = true
	return nil
}

// This can discharge only an isolated resource-fork watch. Never clear
// independent obligations from inode, stream or changed-name receipts.
func (s *indexedCLI) sameFrozenFork(name string, ino uint64, digest [32]byte) bool {
	source := apfs.NewSnapshotFS(fs.NewLocal(), s.src)
	p, err := source.MetadataPath(name)
	if err != nil {
		return false
	}
	var st unix.Stat_t
	if unix.Lstat(p, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Ino != ino ||
		uint64(st.Dev) != s.src.DeviceID() || st.Flags&0x60 != 0 {
		return false
	}
	const fork = "com.apple.ResourceFork"
	size, err := unix.Lgetxattr(p, fork, nil)
	if err != nil || size <= 0 || size > archiver.MaxIndexedFork {
		return false
	}
	buf := make([]byte, size)
	n, err := unix.Lgetxattr(p, fork, buf)
	return err == nil && n == size && sha256.Sum256(buf) == digest
}
