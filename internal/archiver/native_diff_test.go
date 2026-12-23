//go:build darwin

package archiver

import (
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/restic/restic/internal/apfs"
	"github.com/restic/restic/internal/data"
	"github.com/restic/restic/internal/fs"
	"github.com/restic/restic/internal/fsevents"
	"github.com/restic/restic/internal/repository"
)

// Exercise the same archive pipeline in the event and native modes against an
// independent full read, without creating APFS snapshots or using a real repo.
func TestNativeArchiveModes(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, dir := range []string{"src/open", "src/quiet", "src/old", "src/link"} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	write := func(p, s string) {
		t.Helper()
		if err := os.WriteFile(p, []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("src/quiet/keep", "same")
	write("src/open/log", "abc")
	write("src/open/tagged", "force via native ID even with identical stat")
	write("src/old/data", "moved")
	write("src/open/remove", "deleted")
	if err := os.Link("src/old/data", "src/link/alias"); err != nil {
		t.Fatal(err)
	}
	repo := repository.TestRepository(t)
	run := func(opts Options, parent *data.Snapshot) (*data.Snapshot, *spyFS, bool) {
		t.Helper()
		spy := &spyFS{FS: fs.NewLocal()}
		arch := New(repo, spy, opts)
		var seen atomic.Bool
		arch.StartFile = func(name string) {
			if filepath.Base(name) == "tagged" {
				seen.Store(true)
			}
		}
		sn, _, _, err := arch.Snapshot(t.Context(), []string{"src"}, SnapshotOptions{ParentSnapshot: parent, Time: time.Now()})
		if err != nil {
			t.Fatal(err)
		}
		return sn, spy, seen.Load()
	}
	parent, _, _ := run(Options{}, nil)
	file, err := os.OpenFile("src/open/log", os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if _, err := file.WriteAt([]byte("xyz"), 0); err != nil {
		t.Fatal(err)
	}
	if err := file.Sync(); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename("src/old", "src/moved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove("src/open/remove"); err != nil {
		t.Fatal(err)
	}
	write("src/moved/data", "edited")
	write("src/open/added", "created")
	want, _, _ := run(Options{ForceReadFiles: true}, parent)
	var paths []fsevents.DirtyEntry
	ids := map[uint64]struct{}{999999999: {}}
	for _, p := range []string{"src/open/log", "src/open/tagged", "src/open/remove", "src/open/added", "src/old", "src/moved", "src/link/alias"} {
		abs, err := filepath.Abs(p)
		if err != nil {
			t.Fatal(err)
		}
		paths = append(paths, fsevents.DirtyEntry{Path: abs, MustScanSubDirs: p == "src/moved" || p == "src/old"})
		if fi, err := fs.NewLocal().Lstat(p); err == nil {
			ids[fi.Inode] = struct{}{}
		}
	}
	for _, test := range []struct {
		name string
		opts Options
		walk bool
	}{
		{"resolved", Options{FSEventsDirtyIndex: fsevents.NewDirtyPathIndex(paths)}, false},
		{"native", Options{NativeChanges: &apfs.NativeChanges{IDs: ids}}, true},
	} {
		got, spy, seen := run(test.opts, parent)
		assertLogicalSnapshotEqual(t, repo, got, want)
		if *got.Tree != *want.Tree {
			t.Errorf("%s root tree mismatch", test.name)
		}
		if !seen {
			t.Errorf("%s missed a dirty file with matching stat", test.name)
		}
		visited := false
		for _, p := range spy.opened {
			if filepath.Base(p) == "keep" {
				visited = true
			}
		}
		if visited != test.walk {
			t.Errorf("%s quiet visit=%v", test.name, visited)
		}
	}
}
