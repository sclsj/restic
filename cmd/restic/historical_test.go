package main

import (
	"github.com/restic/restic/internal/apfs"
	"github.com/restic/restic/internal/archiver"
	"github.com/restic/restic/internal/data"
	"github.com/restic/restic/internal/global"
	"testing"
	"time"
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

func TestHistoricalParentScope(t *testing.T) {
	h := archiver.ResumeHeader{RepoID: "R", Selection: "S", StartedAt: time.Now()}
	parent := &data.Snapshot{Excludes: []string{"one", "!two"}, Summary: &data.SnapshotSummary{BackupEnd: h.StartedAt.Add(9 * 24 * time.Hour)}}
	if !historicalScopeMatches(h, "R", "S", parent.Excludes, parent) {
		t.Fatal("resumed parent should be eligible")
	}
	if historicalScopeMatches(h, "other", "S", parent.Excludes, parent) || historicalScopeMatches(h, "R", "other", parent.Excludes, parent) ||
		historicalScopeMatches(h, "R", "S", []string{"!two", "one"}, parent) {
		t.Fatal("scope conflict accepted")
	}
	parent.Summary.BackupEnd = h.StartedAt.Add(-time.Minute)
	if historicalScopeMatches(h, "R", "S", parent.Excludes, parent) {
		t.Fatal("parent completed before WAL was created")
	}
}
