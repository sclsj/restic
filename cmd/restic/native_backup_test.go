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
	o := BackupOptions{UseFsSnapshot: true, ExcludeOtherFS: true, APFSNativeDiff: true}
	if err := validateNativeOptions(o); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*BackupOptions){
		func(o *BackupOptions) { o.UseFsSnapshot = false }, func(o *BackupOptions) { o.ExcludeOtherFS = false }, func(o *BackupOptions) { o.UseFSEvents = true },
		func(o *BackupOptions) { o.IgnoreInode = true }, func(o *BackupOptions) { o.IgnoreCtime = true }, func(o *BackupOptions) { o.WithAtime = true }, func(o *BackupOptions) { o.APFSSnapshotDiff = true },
		func(o *BackupOptions) { o.APFSSnapshotVolume = "/other" }, func(o *BackupOptions) { o.Stdin = true }, func(o *BackupOptions) { o.FSEventsBootstrap = true },
	} {
		bad := o
		change(&bad)
		if validateNativeOptions(bad) == nil {
			t.Errorf("invalid options %+v", bad)
		}
	}
	a := computeBackupSelectionFingerprint(o, []string{"/src"})
	o.APFSNativeDiff = false
	if a == computeBackupSelectionFingerprint(o, []string{"/src"}) {
		t.Fatal("WAL scope overlaps regular backup")
	}
}

func TestNativeBaseline(t *testing.T) {
	repo := repository.TestRepository(t)
	tree := restic.Hash([]byte("tree"))
	p := &data.Snapshot{Hostname: "host", Tree: &tree}
	id, err := data.SaveSnapshot(t.Context(), repo, p)
	if err != nil {
		t.Fatal(err)
	}
	p, err = data.LoadSnapshot(t.Context(), repo, id)
	if err != nil {
		t.Fatal(err)
	}
	current := &apfs.SnapshotHandle{UUID: "new"}
	b := nativeBaseline{Host: "host", Cursor: fsevents.CursorState{Mode: nativeVersion, BaselineVersion: fsevents.BaselineVersion, Selection: "policy", SnapshotID: id.String(), VolumeUUID: "disk", APFSSnapshotName: "old", APFSSnapshotUUID: "old-id"}}
	if !b.matches(p, "host", "policy", "disk", current) {
		t.Fatal("matching baseline declined")
	}
	if b.matches(nil, "host", "policy", "disk", current) || b.matches(p, "other", "policy", "disk", current) || b.matches(p, "host", "other", "disk", current) || b.matches(p, "host", "policy", "other", current) {
		t.Fatal("wrong parent scope accepted")
	}
	current.UUID = "old-id"
	if b.matches(p, "host", "policy", "disk", current) {
		t.Fatal("identical pair accepted")
	}
}
