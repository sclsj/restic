package main

import (
	"testing"

	"github.com/restic/restic/internal/apfs"
)

func TestDataEventSelection(t *testing.T) {
	opts := BackupOptions{UseFsSnapshot: true, UseFSEvents: true, ExcludeOtherFS: true, ExcludeCloudFiles: true, ExcludeCaches: true, ExcludeTMExcluded: true}
	paths := []string{apfs.DefaultDataVolume}
	if !useDataEvents(opts, paths, "") {
		t.Fatal("expected exact Data volume selection")
	}
	if useDataEvents(opts, paths, "pinned") || useDataEvents(opts, []string{"/"}, "") || useDataEvents(opts, append(paths, "/Users"), "") {
		t.Fatal("accepted an ambiguous source")
	}
	for _, alter := range []func(*BackupOptions){
		func(o *BackupOptions) { o.ExcludeOtherFS = false },
		func(o *BackupOptions) { o.UseFsSnapshot = false },
		func(o *BackupOptions) { o.UseFSEvents = false },
		func(o *BackupOptions) { o.APFSSnapshotVolume = "/Volumes/other" },
		func(o *BackupOptions) { o.WithAtime = true },
		func(o *BackupOptions) { o.ExcludeIfPresent = []string{"custom"} },
	} {
		copy := opts
		alter(&copy)
		if useDataEvents(copy, paths, "") {
			t.Fatalf("accepted unsupported selection")
		}
	}
}
