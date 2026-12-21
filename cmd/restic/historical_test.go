package main

import (
	"github.com/restic/restic/internal/apfs"
	"github.com/restic/restic/internal/global"
	"testing"
)

func TestHistoricalOptions(t *testing.T) {
	o := BackupOptions{FSEventsBootstrap: true, FSEventsBootstrapWAL: "legacy", Parent: "a0b10000", UseFSEvents: true, UseFsSnapshot: true, ExcludeOtherFS: true}
	check := func(o BackupOptions) error { return o.Check(global.Options{}, []string{apfs.DefaultDataVolume}) }
	if err := check(o); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*BackupOptions){
		func(b *BackupOptions) { b.Resume = true }, func(b *BackupOptions) { b.Parent = "latest" }, func(b *BackupOptions) { b.FSEventsBootstrap = false },
		func(b *BackupOptions) { b.ResumeJournalPath = "legacy" }, func(b *BackupOptions) { b.IgnoreCtime = true }, func(b *BackupOptions) { b.APFSSnapshotDiff = true },
	} {
		b := o
		mutate(&b)
		if check(b) == nil {
			t.Fatal("unsafe migration options")
		}
	}
}
