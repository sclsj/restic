package archiver

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/restic/restic/internal/data"
	"github.com/restic/restic/internal/fs"
	"github.com/restic/restic/internal/fsevents"
	"github.com/restic/restic/internal/repository"
	"github.com/restic/restic/internal/restic"
)

func TestBootstrapRequiresStrictFileMetadata(t *testing.T) {
	now := time.Now()
	fi := &fs.ExtendedFileInfo{Links: 1, Inode: 17, Size: 5, ChangeTime: now, ModTime: now}
	original := data.Node{Type: data.NodeTypeFile, Links: 1, Inode: 17, Size: 5, ChangeTime: now, ModTime: now}
	if !canReuseParentFile(fi, &original, 0) {
		t.Fatal("matching regular file rejected")
	}
	if canReuseParentFile(fi, nil, 0) || canReuseParentFile(fi, &original, ChangeIgnoreCtime) {
		t.Fatal("relaxed metadata accepted")
	}
	for _, mutate := range []func(*data.Node){
		func(n *data.Node) { n.ChangeTime = n.ChangeTime.Add(time.Nanosecond) },
		func(n *data.Node) { n.ModTime = n.ModTime.Add(time.Nanosecond) },
		func(n *data.Node) { n.Inode++ },
		func(n *data.Node) { n.Links++ },
		func(n *data.Node) { n.Size++ },
		func(n *data.Node) { n.Error = "source read failed" },
		func(n *data.Node) { n.Type = data.NodeTypeSymlink },
	} {
		n := original
		mutate(&n)
		if canReuseParentFile(fi, &n, 0) {
			t.Fatalf("unsafe bootstrap reuse %+v", n)
		}
	}
	fi.Links = 2
	if canReuseParentFile(fi, &original, 0) {
		t.Fatal("new hardlink accepted")
	}
}

func TestBootstrapVisitsEveryDirectoryAndMatchesFullRead(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.MkdirAll("src/nested", 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name, contents string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join("src/nested", name), []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("keep", "unchanged")
	write("change", "before")
	write("delete", "remove")
	r := repository.TestRepository(t)
	run := func(opts Options, parent *data.Snapshot) (*data.Snapshot, uint64) {
		t.Helper()
		a := New(r, fs.NewLocal(), opts)
		s, _, _, err := a.Snapshot(t.Context(), []string{"src"}, SnapshotOptions{Time: time.Now(), ParentSnapshot: parent})
		if err != nil {
			t.Fatal(err)
		}
		return s, a.BootstrapFiles()
	}
	parent, _ := run(Options{}, nil)
	if err := os.Remove("src/nested/delete"); err != nil {
		t.Fatal(err)
	}
	write("change", "different contents")
	write("added", "new")
	got, reused := run(Options{BootstrapParent: true}, parent)
	if reused != 1 {
		t.Fatalf("expected to reuse only keep, got %d", reused)
	}
	// A dirty event vetoes a metadata match. An empty replay must still
	// notice added and removed files in an otherwise clean subtree.
	path, err := filepath.Abs("src/nested/keep")
	if err != nil {
		t.Fatal(err)
	}
	dirty, n := run(Options{BootstrapParent: true, BootstrapInvalidations: fsevents.NewDirtyPathIndex([]fsevents.DirtyEntry{{Path: path}})}, parent)
	if n != 0 {
		t.Fatal("reused event-dirty file")
	}
	clean, _ := run(Options{BootstrapParent: true, BootstrapInvalidations: fsevents.NewDirtyPathIndex(nil)}, parent)
	full, _ := run(Options{ForceReadFiles: true}, parent)
	assertSnapshotsEqual(t, "bootstrap", r, got, full)
	assertSnapshotsEqual(t, "dirty history", r, dirty, full)
	assertSnapshotsEqual(t, "empty history", r, clean, full)
}

func TestNestedSummaryRechecksDescendants(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.MkdirAll("src/nested", 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("src/nested/file", []byte("payload"), 0600); err != nil {
		t.Fatal(err)
	}
	repo := repository.TestRepository(t)
	snap, _, _, err := New(repo, fs.NewLocal(), Options{}).Snapshot(t.Context(), []string{"src"}, SnapshotOptions{Time: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	paths := map[string]*data.Node{}
	collectTreeFiles(t, repo, *snap.Tree, "", paths)
	child := paths["/src"]
	if child == nil || child.Subtree == nil {
		t.Fatal("missing child")
	}
	r := &summaryTestRepo{Repository: repo, cache: map[restic.ID][]byte{}}
	a := New(r, fs.NewLocal(), Options{})
	if _, ok := a.inspectSkippedSubtree(t.Context(), *child.Subtree); !ok {
		t.Fatal("cannot seed child")
	}
	r.treeLoads = 0
	s, ok := a.inspectSkippedSubtree(t.Context(), *snap.Tree)
	if !ok || s.Files != 1 || s.Dirs != 2 || s.Bytes != 7 || r.treeLoads != 1 {
		t.Fatalf("nested hit invalid: files %d dirs %d bytes %d loads %d", s.Files, s.Dirs, s.Bytes, r.treeLoads)
	}
	r.absent = restic.BlobHandle{Type: restic.DataBlob, ID: restic.Hash([]byte("payload"))}
	if _, ok := a.inspectSkippedSubtree(t.Context(), *snap.Tree); ok {
		t.Fatal("missing nested reference accepted")
	}
}
