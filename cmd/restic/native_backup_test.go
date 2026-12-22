package main

import (
	"github.com/restic/restic/internal/apfs"
	"github.com/restic/restic/internal/data"
	"github.com/restic/restic/internal/fsevents"
	"github.com/restic/restic/internal/repository"
	"github.com/restic/restic/internal/restic"
	"testing"
)

func TestNativeOptions(t *testing.T) {
	good := BackupOptions{UseFsSnapshot: true, APFSNativeDiff: true, ExcludeOtherFS: true, ExcludeCaches: true, ExcludeCloudFiles: true, ExcludeTMExcluded: true}
	if err := validateNativeOptions(good); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*BackupOptions){
		func(o *BackupOptions) { o.UseFsSnapshot = false },
		func(o *BackupOptions) { o.ExcludeOtherFS = false },
		func(o *BackupOptions) { o.UseFSEvents = true },
		func(o *BackupOptions) { o.APFSSnapshotDiff = true },
		func(o *BackupOptions) { o.IgnoreInode = true },
		func(o *BackupOptions) { o.IgnoreCtime = true },
		func(o *BackupOptions) { o.WithAtime = true },
		func(o *BackupOptions) { o.ExcludeIfPresent = []string{"custom"} },
		func(o *BackupOptions) { o.APFSSnapshotVolume = "/Volumes/other" },
	} {
		bad := good
		change(&bad)
		if validateNativeOptions(bad) == nil {
			t.Fatal("unsafe native options accepted")
		}
	}
}

func TestNativeSelectionAndWalk(t *testing.T) {
	const root = apfs.DefaultDataVolume
	old := fsevents.DataBaseline{Recheck: map[string]bool{root + "/cloud": false, root + "/prior": true}}
	now := fsevents.DataBaseline{Recheck: map[string]bool{"/Volumes/disk": true}}
	n := &nativeBackup{}
	p := &apfs.NativePlan{Entries: []fsevents.DirtyEntry{{Path: root + "/changed/file"}}}
	if err := n.apply(p, old, now); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"/cloud", "/prior/file", "/Volumes/disk/file", "/changed/file"} {
		if n.index.ShouldSkipDir(root + name) {
			t.Fatal("lost dependency", name)
		}
	}
	if !n.index.ShouldSkipDir(root+"/quiet") || n.walk != nil {
		t.Fatal("wrong pruning mode")
	}
	bad := fsevents.DataBaseline{Recheck: map[string]bool{"relative": true}}
	if new(nativeBackup).apply(p, bad, now) == nil {
		t.Fatal("relative dependency accepted")
	}
	n = &nativeBackup{}
	p.Stats = apfs.NativeDiffStats{Added: 1, Unresolved: 1}
	if n.apply(p, old, now) == nil {
		t.Fatal("incomplete object set")
	}
	p.WalkIDs = map[uint64]struct{}{42: {}}
	if err := n.apply(p, old, now); err != nil || n.index != nil || len(n.walk) != 1 {
		t.Fatalf("wrong unresolved mode %+v %v", n, err)
	}
}

func TestNativeBaselineBinding(t *testing.T) {
	repo := repository.TestRepository(t)
	tree := restic.Hash([]byte("test-tree"))
	sn := &data.Snapshot{Hostname: "host", Paths: []string{apfs.DefaultDataVolume}, Tree: &tree}
	id, err := data.SaveSnapshot(t.Context(), repo, sn)
	if err != nil {
		t.Fatal(err)
	}
	parent, err := data.LoadSnapshot(t.Context(), repo, id)
	if err != nil {
		t.Fatal(err)
	}
	current := &apfs.SnapshotHandle{UUID: "new"}
	base := nativeBaseline{XID: 1, Host: "host", Data: fsevents.DataBaseline{Recheck: map[string]bool{}, Cursor: fsevents.CursorState{BaselineVersion: fsevents.BaselineVersion, Mode: nativeVersion, SnapshotID: id.String(), Selection: "policy", VolumeUUID: "disk", APFSSnapshotUUID: "old", APFSSnapshotName: "previous"}}}
	match := func(b nativeBaseline) bool { return b.matches(parent, "host", "policy", "disk", current, 2) }
	if !match(base) {
		t.Fatal("baseline rejected")
	}
	for _, change := range []func(*nativeBaseline){
		func(b *nativeBaseline) { b.Data.Cursor.SnapshotID = "wrong" },
		func(b *nativeBaseline) { b.Data.Cursor.Mode = "disk-history" },
		func(b *nativeBaseline) { b.Data.Cursor.Selection = "changed" },
		func(b *nativeBaseline) { b.Data.Cursor.VolumeUUID = "other" },
		func(b *nativeBaseline) { b.Data.Cursor.APFSSnapshotUUID = "new" },
		func(b *nativeBaseline) { b.Data.Cursor.Incomplete = true },
		func(b *nativeBaseline) { b.Data.Recheck = nil },
		func(b *nativeBaseline) { b.Host = "other" },
		func(b *nativeBaseline) { b.XID = 2 },
	} {
		b := base
		change(&b)
		if match(b) {
			t.Fatal("mismatched baseline accepted")
		}
	}
}
