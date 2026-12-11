//go:build darwin

package apfs

import (
	"os"
	"path/filepath"
	"testing"
	"syscall"

	"github.com/restic/restic/internal/fs"
)

// Reproduces P1 bug: "Relative targets can bypass the APFS snapshot"
// Ensures SnapshotFS maps relative paths, root symlinks (/tmp, /var, /etc), firmlinks
// (/Users, /private), and non-default volumes accurately into the mounted snapshot.
func TestSnapshotFSResolvesRelativeAndSymlinkPathsIntoSnapshot(t *testing.T) {
	snapMount := t.TempDir()
	// Create fake snapshot tree mirroring /private/tmp/... inside snapMount.
	liveDir, err := os.MkdirTemp("/tmp", "apfs-rel-test-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	defer os.RemoveAll(liveDir)

	realLiveDir, err := filepath.EvalSymlinks(liveDir)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	folderDir := filepath.Join(liveDir, "folder")
	if err := os.MkdirAll(folderDir, 0755); err != nil {
		t.Fatalf("mkdir folder: %v", err)
	}
	// Live version has "LIVE-MODIFIED".
	if err := os.WriteFile(filepath.Join(folderDir, "doc.txt"), []byte("LIVE-MODIFIED"), 0644); err != nil {
		t.Fatalf("write live doc: %v", err)
	}

	// Snapshot version under snapMount/private/tmp/.../folder/doc.txt has "SNAPSHOT-IMMUTABLE".
	snapDocDir := filepath.Join(snapMount, realLiveDir, "folder")
	if err := os.MkdirAll(snapDocDir, 0755); err != nil {
		t.Fatalf("mkdir snap folder: %v", err)
	}
	if err := os.WriteFile(filepath.Join(snapDocDir, "doc.txt"), []byte("SNAPSHOT-IMMUTABLE"), 0644); err != nil {
		t.Fatalf("write snap doc: %v", err)
	}

	var fakeStat syscall.Stat_t
	if err := syscall.Stat(snapMount, &fakeStat); err != nil { t.Fatal(err) }
	var liveStat syscall.Stat_t
	if err := syscall.Stat(liveDir, &liveStat); err != nil { t.Fatal(err) }
	handle := &SnapshotHandle{
		deviceID: uint64(fakeStat.Dev),
		sourceDeviceID: uint64(liveStat.Dev),
		Name:       "com.apple.TimeMachine.2026-12-10-050000.local",
		DateStamp:  "2026-12-10-050000",
		VolumePath: DefaultDataVolume,
		MountPoint: snapMount,
	}

	// Verify path mapping cases including /tmp root itself and non-default volumes.
	cases := []struct {
		vol  string
		in   string
		want string
	}{
		{DefaultDataVolume, "/Users/alice/doc.txt", filepath.Join(snapMount, "/Users/alice/doc.txt")},
		{DefaultDataVolume, "/System/Volumes/Data/Users/alice/doc.txt", filepath.Join(snapMount, "/Users/alice/doc.txt")},
		{DefaultDataVolume, "/tmp", filepath.Join(snapMount, "/private/tmp")},
		{DefaultDataVolume, "/tmp/foo/bar", filepath.Join(snapMount, "/private/tmp/foo/bar")},
		{DefaultDataVolume, "/var/folders/x", filepath.Join(snapMount, "/private/var/folders/x")},
		{DefaultDataVolume, "/etc/hosts", filepath.Join(snapMount, "/private/etc/hosts")},
		{"/Volumes/External", "/Volumes/External/data/a.bin", filepath.Join(snapMount, "/data/a.bin")},
		{"/Volumes/External", "/Users/alice/other", "/Users/alice/other"},
	}
	for _, tc := range cases {
		h := &SnapshotHandle{VolumePath: tc.vol, MountPoint: snapMount}
		if got := h.ResolveSnapshotPath(tc.in); got != tc.want {
			t.Errorf("ResolveSnapshotPath(vol=%q, %q) = %q, want %q", tc.vol, tc.in, got, tc.want)
		}
	}

	// Change working directory to liveDir and open relative "folder/doc.txt" through SnapshotFS:
	// MUST read "SNAPSHOT-IMMUTABLE" from snapMount, NOT "LIVE-MODIFIED" from liveDir!
	t.Chdir(liveDir)
	sfs := NewSnapshotFS(fs.NewLocal(), handle)

	fi, err := sfs.Lstat("folder/doc.txt")
	if err != nil {
		t.Fatalf("SnapshotFS.Lstat relative: %v", err)
	}
	if fi.Size != int64(len("SNAPSHOT-IMMUTABLE")) {
		t.Fatalf("SnapshotFS.Lstat read live file instead of snapshot: size=%d, want %d", fi.Size, len("SNAPSHOT-IMMUTABLE"))
	}

	f, err := sfs.OpenFile("folder/doc.txt", 0, false)
	if err != nil {
		t.Fatalf("SnapshotFS.OpenFile relative: %v", err)
	}
	defer f.Close()
	buf := make([]byte, 64)
	n, _ := f.Read(buf)
	if got := string(buf[:n]); got != "SNAPSHOT-IMMUTABLE" {
		t.Fatalf("SnapshotFS.OpenFile relative bypassed snapshot: got %q, want %q", got, "SNAPSHOT-IMMUTABLE")
	}
	// Even a same-device absolute symlink must not escape the snapshot.
	if err := os.Symlink(folderDir, filepath.Join(filepath.Dir(snapDocDir), "escape")); err != nil { t.Fatal(err) }
	if f, err := sfs.OpenFile("escape/doc.txt", 0, false); err == nil {
		_ = f.Close()
		t.Fatal("intermediate symlink escaped snapshot")
	}
	if _, err := sfs.Lstat("escape/doc.txt"); err == nil { t.Fatal("Lstat escaped snapshot") }
	if fi, err := sfs.Lstat("escape"); err != nil || fi.Mode&os.ModeSymlink == 0 { t.Fatalf("final symlink must be archivable: %v %v", fi, err) }
	if f, err := sfs.OpenFile("/usr/bin/sh", 0, false); err == nil {
		_ = f.Close()
		t.Fatal("uncovered path read from live filesystem")
	}
	wrong := &SnapshotHandle{VolumePath: handle.VolumePath, MountPoint: handle.MountPoint, deviceID: handle.deviceID+1, sourceDeviceID: handle.sourceDeviceID}
	if f, err := NewSnapshotFS(fs.NewLocal(), wrong).OpenFile("folder/doc.txt", 0, false); err == nil {
		_ = f.Close()
		t.Fatal("unverified device accepted")
	}
}

func TestVerifySnapshotMountIdentity(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil { t.Fatal(err) }
	var st syscall.Statfs_t
	set := func(dst []int8, s string) {
		clear(dst)
		for i := range s { dst[i] = int8(s[i]) }
	}
	set(st.Mntonname[:], root)
	set(st.Fstypename[:], "apfs")
	set(st.Mntfromname[:], "snapshot@/dev/disk1s1")
	st.Flags = 1 // MNT_RDONLY
	if err := verifySnapshotMount(st, root, "snapshot", "/dev/disk1s1"); err != nil { t.Fatal(err) }
	for _, tc := range []struct{
		name string
		mutate func(*syscall.Statfs_t)
	}{
		{"wrong snapshot", func(s *syscall.Statfs_t) { set(s.Mntfromname[:], "other@/dev/disk1s1") }},
		{"wrong volume", func(s *syscall.Statfs_t) { set(s.Mntfromname[:], "snapshot@/dev/disk2s1") }},
		{"not read-only", func(s *syscall.Statfs_t) { s.Flags = 0 }},
		{"wrong filesystem", func(s *syscall.Statfs_t) { set(s.Fstypename[:], "hfs") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := st
			tc.mutate(&bad)
			if err := verifySnapshotMount(bad, root, "snapshot", "/dev/disk1s1"); err == nil { t.Fatal("wrong mount identity accepted") }
		})
	}
}

func TestArchiveOnlyAncestorDoesNotAuthorizeLiveReads(t *testing.T) {
	for _, tc := range []struct{volume, path string; want bool}{
		{DefaultDataVolume,"/System",true},
		{DefaultDataVolume,"/System/Volumes",true},
		{DefaultDataVolume,"/System/Volumes/Data",false},
		{DefaultDataVolume,"/usr/bin",false},
		{"/Volumes/External","/Volumes",true},
		{"/Volumes/External","/Volumes/External",false},
		{"/Volumes/External","/Volumes/External/dir",false},
		{"/Volumes/External","/Volumes/Other",false},
	} {
		h:=&SnapshotHandle{VolumePath:tc.volume,MountPoint:t.TempDir()}
		s:=NewSnapshotFS(fs.NewLocal(),h)
		if got:=s.ArchiveOnlyAncestor(tc.path);got!=tc.want {t.Fatalf("volume=%q path=%q got=%v want=%v",tc.volume,tc.path,got,tc.want)}
	}
}
