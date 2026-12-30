//go:build darwin && arm64 && cgo

package main

import (
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/restic/restic/internal/apfs"
	"github.com/restic/restic/internal/archiver"
	"github.com/restic/restic/internal/fs"
	"github.com/restic/restic/internal/macos"
	"golang.org/x/sys/unix"
)

func init() { indexedPlatform = lockIndexedDarwin }

func lockIndexedDarwin(s *indexedCLI, dir string) error {
	build, err := syscall.Sysctl("kern.osversion")
	if err != nil || (build != "24H241" && build != "25G342") {
		return errors.New("unqualified macOS build for indexed replication")
	}
	s.scope += ":" + build
	s.checkMounts = func() error {
		if resolved, err := filepath.EvalSymlinks(s.root); err != nil || resolved != s.root {
			return errors.New("indexed source must be canonical")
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
			if path == s.volumePath {
				found = true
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
	var info, source unix.Stat_t
	if unix.Fstat(fd, &info) != nil || unix.Stat(s.volumePath, &source) != nil || info.Dev == source.Dev ||
		info.Mode&077 != 0 || int(info.Uid) != os.Geteuid() {
		_ = f.Close()
		return errors.New("indexed state must be private and outside the source volume")
	}
	if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = f.Close()
		return errors.New("cannot lock indexed state for exclusive use")
	}
	s.dir = f
	// The shared macOS filter treats an unreadable xattr as absent. Here
	// a failed lookup cannot authorize inherited selection or publication.
	s.checkTM = func(name string) bool {
		if macos.IsTimeMachineExcludedByName(name) {
			return true
		}
		source := apfs.NewSnapshotFS(fs.NewLocal(), s.src)
		p, err := source.MetadataPath(name)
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
