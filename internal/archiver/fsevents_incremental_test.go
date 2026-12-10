package archiver

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/restic/restic/internal/apfs"
	"github.com/restic/restic/internal/data"
	"github.com/restic/restic/internal/fs"
	"github.com/restic/restic/internal/fsevents"
	"github.com/restic/restic/internal/repository"
	"github.com/restic/restic/internal/restic"
)

// spyFS wraps fs.Local and records every OpenFile path so tests can prove clean
// subtrees were genuinely skipped without opening/readdir-ing their children.
type spyFS struct {
	fs.FS
	mu     sync.Mutex
	opened []string
}

func (s *spyFS) OpenFile(name string, flag int, metadataOnly bool) (fs.File, error) {
	s.mu.Lock()
	s.opened = append(s.opened, filepath.ToSlash(name))
	s.mu.Unlock()
	return s.FS.OpenFile(name, flag, metadataOnly)
}

func (s *spyFS) countPrefix(prefix string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := filepath.ToSlash(prefix)
	n := 0
	for _, item := range s.opened {
		if item == p || strings.HasPrefix(item, p+"/") {
			n++
		}
	}
	return n
}

func (s *spyFS) reset() {
	s.mu.Lock()
	s.opened = nil
	s.mu.Unlock()
}

// collectTreeFiles walks a saved restic snapshot tree and returns snapshotPath -> node summary.
func collectTreeFiles(t *testing.T, repo restic.Loader, treeID restic.ID, prefix string, out map[string]*data.Node) {
	t.Helper()
	tree, err := data.LoadTree(context.Background(), repo, treeID)
	if err != nil {
		t.Fatalf("LoadTree(%v): %v", treeID, err)
	}
	for item := range tree {
		if item.Error != nil {
			t.Fatalf("tree iter error: %v", item.Error)
		}
		n := item.Node
		p := prefix + "/" + n.Name
		out[p] = n
		if n.Type == data.NodeTypeDir && n.Subtree != nil {
			collectTreeFiles(t, repo, *n.Subtree, p, out)
		}
	}
}

func assertSnapshotsEqual(t *testing.T, label string, repo restic.Loader, gotSnap, refSnap *data.Snapshot) {
	t.Helper()
	gotMap := make(map[string]*data.Node)
	refMap := make(map[string]*data.Node)
	collectTreeFiles(t, repo, *gotSnap.Tree, "", gotMap)
	collectTreeFiles(t, repo, *refSnap.Tree, "", refMap)

	if len(gotMap) != len(refMap) {
		t.Fatalf("%s: node count mismatch: got %d, want %d", label, len(gotMap), len(refMap))
	}
	for p, refNode := range refMap {
		gotNode, ok := gotMap[p]
		if !ok {
			t.Fatalf("%s: missing path %q in incremental snapshot", label, p)
		}
		if gotNode.Type != refNode.Type || gotNode.Size != refNode.Size {
			t.Fatalf("%s: node %q mismatch: got (type=%s size=%d), want (type=%s size=%d)",
				label, p, gotNode.Type, gotNode.Size, refNode.Type, refNode.Size)
		}
		if len(gotNode.Content) != len(refNode.Content) {
			t.Fatalf("%s: node %q content blob count mismatch: got %d, want %d",
				label, p, len(gotNode.Content), len(refNode.Content))
		}
		for i := range refNode.Content {
			if !gotNode.Content[i].Equal(refNode.Content[i]) {
				t.Fatalf("%s: node %q blob[%d] hash mismatch: got %v, want %v",
					label, p, i, gotNode.Content[i], refNode.Content[i])
			}
		}
	}

	if gotSnap.Summary != nil && refSnap.Summary != nil {
		if gotSnap.Summary.TotalBytesProcessed != refSnap.Summary.TotalBytesProcessed {
			t.Fatalf("%s: Summary.TotalBytesProcessed mismatch: got %d, want %d",
				label, gotSnap.Summary.TotalBytesProcessed, refSnap.Summary.TotalBytesProcessed)
		}
		if gotSnap.Summary.TotalFilesProcessed != refSnap.Summary.TotalFilesProcessed {
			t.Fatalf("%s: Summary.TotalFilesProcessed mismatch: got %d, want %d",
				label, gotSnap.Summary.TotalFilesProcessed, refSnap.Summary.TotalFilesProcessed)
		}
	}
}

func TestFSEventsIncrementalBackupAllFourModes(t *testing.T) {
	ctx := context.Background()
	repo := repository.TestRepository(t)
	root := t.TempDir()

	// Build initial multi-directory layout:
	//   root/cleanA/file1.txt, root/cleanA/deep/file2.txt
	//   root/cleanB/nested/keep.txt
	//   root/dirty/mod.txt, root/dirty/del.txt
	//   root/movable/sub/item.txt
	mustWrite := func(rel, content string) string {
		full := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatalf("mkdir %s: %v", rel, err)
		}
		if err := os.WriteFile(full, []byte(content), 0644); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
		return full
	}

	mustWrite("cleanA/file1.txt", "clean-a-1")
	mustWrite("cleanA/deep/file2.txt", "clean-a-2")
	mustWrite("cleanB/nested/keep.txt", "clean-b-nested")
	modPath := mustWrite("dirty/mod.txt", "version-1")
	delPath := mustWrite("dirty/del.txt", "will-be-deleted")
	mustWrite("movable/sub/item.txt", "movable-content")

	spy := &spyFS{FS: fs.NewLocal()}

	runSnap := func(parent *data.Snapshot, dirtyIdx *fsevents.DirtyPathIndex) *data.Snapshot {
		spy.reset()
		arch := New(repo, spy, Options{
			ReadConcurrency:    2,
			FSEventsDirtyIndex: dirtyIdx,
		})
		arch.Error = func(item string, err error) error {
			t.Fatalf("archiver error on %q: %v", item, err)
			return err
		}
		sn, _, _, err := arch.Snapshot(ctx, []string{root}, SnapshotOptions{
			Time:           time.Now(),
			ParentSnapshot: parent,
		})
		if err != nil {
			t.Fatalf("Snapshot failed: %v", err)
		}
		return sn
	}

	// Baseline Snapshot 1 (Mode 4: first backup full scan).
	snap1 := runSnap(nil, nil)

	// --- Mutate for Mode 1 (Full live FSEvents: file-level events) ---
	time.Sleep(20 * time.Millisecond)
	if err := os.WriteFile(modPath, []byte("version-2-modified-longer"), 0644); err != nil {
		t.Fatalf("modify mod.txt: %v", err)
	}
	if err := os.Remove(delPath); err != nil {
		t.Fatalf("remove del.txt: %v", err)
	}
	addedPath := mustWrite("dirty/added.txt", "brand-new-file")

	// Reference full-scan snapshot (ground truth).
	refMode1 := runSnap(snap1, nil)

	// Live FSEvents fine-grained dirty entries covering dirty/ mutations only.
	liveIdx := fsevents.NewDirtyPathIndex([]fsevents.DirtyEntry{
		{Path: modPath, Flags: 0x00010000},
		{Path: delPath, Flags: 0x00000200},
		{Path: addedPath, Flags: 0x00000100},
	})
	snapMode1 := runSnap(snap1, liveIdx)

	// Prove cleanA/deep and cleanB/nested files were NEVER opened or scanned!
	if opens := spy.countPrefix(filepath.Join(root, "cleanA", "deep")); opens != 0 {
		t.Fatalf("Mode 1 (live FSEvents): expected 0 opens inside cleanA/deep, got %d", opens)
	}
	if opens := spy.countPrefix(filepath.Join(root, "cleanB", "nested")); opens != 0 {
		t.Fatalf("Mode 1 (live FSEvents): expected 0 opens inside cleanB/nested, got %d", opens)
	}
	assertSnapshotsEqual(t, "Mode1_LiveFSEvents", repo, snapMode1, refMode1)

	// --- Mode 2 (Interrupted FSEvents + directory rename with FlagItemRenamed) ---
	movedDst := filepath.Join(root, "cleanA", "moved_sub")
	if err := os.Rename(filepath.Join(root, "movable", "sub"), movedDst); err != nil {
		t.Fatalf("rename dir: %v", err)
	}
	mustWrite("cleanA/moved_sub/extra.txt", "added-after-rename")

	refMode2 := runSnap(snapMode1, nil)
	// Simulate interrupted/restarted daemon emitting FlagItemRenamed (0x800) on moved dir + parent.
	interruptedIdx := fsevents.NewDirtyPathIndex([]fsevents.DirtyEntry{
		{Path: filepath.Join(root, "movable"), Flags: 0x00000800},
		{Path: movedDst, Flags: 0x00000800},
	})
	snapMode2 := runSnap(snapMode1, interruptedIdx)

	if opens := spy.countPrefix(filepath.Join(root, "cleanB", "nested")); opens != 0 {
		t.Fatalf("Mode 2 (interrupted FSEvents): expected 0 opens inside untouched cleanB/nested, got %d", opens)
	}
	assertSnapshotsEqual(t, "Mode2_InterruptedAndRename", repo, snapMode2, refMode2)

	// --- Mode 3 (Daemon NOT running -> coarse folder-level /.fseventsd disk replay) ---
	// Modify & add inside cleanB/nested, and pass ONLY the coarse folder path (NO filenames!).
	mustWrite("cleanB/nested/keep.txt", "clean-b-nested-v2")
	mustWrite("cleanB/nested/new_in_coarse.txt", "caught-by-coarse-folder-replay")

	refMode3 := runSnap(snapMode2, nil)
	coarseDiskIdx := fsevents.NewDirtyPathIndex([]fsevents.DirtyEntry{
		{Path: filepath.Join(root, "cleanB", "nested")}, // folder-only coarse event like /.fseventsd
	})
	snapMode3 := runSnap(snapMode2, coarseDiskIdx)

	// Prove untouched cleanA/deep and dirty/ were skipped during coarse disk replay!
	if opens := spy.countPrefix(filepath.Join(root, "cleanA", "deep")); opens != 0 {
		t.Fatalf("Mode 3 (coarse /.fseventsd replay): expected 0 opens inside cleanA/deep, got %d", opens)
	}
	if opens := spy.countPrefix(filepath.Join(root, "dirty", "added.txt")); opens != 0 {
		t.Fatalf("Mode 3 (coarse /.fseventsd replay): expected 0 opens inside dirty/added.txt, got %d", opens)
	}
	assertSnapshotsEqual(t, "Mode3_CoarseDiskHistory", repo, snapMode3, refMode3)

	// --- Mode 4 (Fallback to full scan: FSEventsDirtyIndex == nil) ---
	mustWrite("cleanA/deep/file2.txt", "mutated-without-fsevents")
	snapMode4 := runSnap(snapMode3, nil)
	if opens := spy.countPrefix(filepath.Join(root, "cleanA", "deep", "file2.txt")); opens == 0 {
		t.Fatal("Mode 4 (full-scan fallback): expected cleanA/deep/file2.txt to be scanned")
	}
	files4 := make(map[string]*data.Node)
	collectTreeFiles(t, repo, *snapMode4.Tree, "", files4)
	foundMutated := false
	for p, n := range files4 {
		if strings.HasSuffix(p, "/cleanA/deep/file2.txt") && n.Size == uint64(len("mutated-without-fsevents")) {
			foundMutated = true
		}
	}
	if !foundMutated {
		t.Fatal("Mode 4 (full-scan fallback): failed to detect unrecorded file mutation")
	}
}

func TestIncrementalBackupPreservesDarwinSparseExtentsOnUnchangedFile(t *testing.T) {
	ctx := context.Background()
	repo := repository.TestRepository(t)
	root := t.TempDir()

	vmPath := filepath.Join(root, "vm.img")
	payload := []byte("sparse-vm-allocated-chunk-data")
	if err := os.WriteFile(vmPath, payload, 0644); err != nil {
		t.Fatalf("write vm.img: %v", err)
	}

	arch1 := New(repo, fs.NewLocal(), Options{})
	snap1, _, _, err := arch1.Snapshot(ctx, []string{root}, SnapshotOptions{Time: time.Now()})
	if err != nil {
		t.Fatalf("snap1: %v", err)
	}

	// Inject synthetic darwin.sparse_extents metadata onto vm.img in snap1's tree and save it
	// to verify that an unchanged incremental Snapshot 2 preserves TypeDarwinSparseExtents!
	fakeExtents, _ := json.Marshal([]apfs.Extent{
		{LogicalOffset: 0, Length: int64(len(payload)), PhysicalOffset: 4096},
	})
	var patchTree func(treeID restic.ID) restic.ID
	patchTree = func(treeID restic.ID) restic.ID {
		tr, err := data.LoadTree(ctx, repo, treeID)
		if err != nil {
			t.Fatalf("LoadTree: %v", err)
		}
		var nodes []*data.Node
		for item := range tr {
			n := item.Node
			if n.Type == data.NodeTypeDir && n.Subtree != nil {
				newSub := patchTree(*n.Subtree)
				n.Subtree = &newSub
			}
			if n.Name == "vm.img" {
				n.GenericAttributes = map[data.GenericAttributeType]json.RawMessage{
					data.TypeDarwinSparseExtents: fakeExtents,
				}
			}
			nodes = append(nodes, n)
		}
		var newID restic.ID
		err = repo.WithBlobUploader(ctx, func(ctx context.Context, uploader restic.BlobSaverWithAsync) error {
			var sErr error
			nodeIter := func(yield func(data.NodeOrError) bool) {
				for _, n := range nodes {
					if !yield(data.NodeOrError{Node: n}) {
						return
					}
				}
			}
			newID, sErr = data.SaveTree(ctx, uploader, nodeIter)
			return sErr
		})
		if err != nil {
			t.Fatalf("SaveTree: %v", err)
		}
		return newID
	}
	patchedRoot := patchTree(*snap1.Tree)
	snap1.Tree = &patchedRoot

	// Run unchanged incremental Snapshot 2.
	arch2 := New(repo, fs.NewLocal(), Options{})
	snap2, _, _, err := arch2.Snapshot(ctx, []string{root}, SnapshotOptions{
		Time:           time.Now(),
		ParentSnapshot: snap1,
	})
	if err != nil {
		t.Fatalf("snap2: %v", err)
	}

	files2 := make(map[string]*data.Node)
	collectTreeFiles(t, repo, *snap2.Tree, "", files2)
	var vmNode *data.Node
	for p, n := range files2 {
		if strings.HasSuffix(p, "/vm.img") {
			vmNode = n
		}
	}
	if vmNode == nil {
		t.Fatal("vm.img missing in incremental snapshot 2")
	}
	raw, ok := vmNode.GenericAttributes[data.TypeDarwinSparseExtents]
	if !ok || string(raw) != string(fakeExtents) {
		t.Fatalf("darwin.sparse_extents dropped on unchanged incremental file: got %q, want %q", string(raw), string(fakeExtents))
	}
}

// Reproduces P1 bug: "Relative backup targets miss changes the daemon actually recorded"
// Backing up relative target "folder" when FSEvents reports the absolute canonical path
// must detect the edit and archive the new contents ("two"), never reusing "one".
func TestFSEventsRelativeAndSymlinkedTargetCapturesDaemonEdit(t *testing.T) {
	ctx := context.Background()
	repo := repository.TestRepository(t)

	realBase := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(realBase); err == nil {
		realBase = resolved
	}
	folderDir := filepath.Join(realBase, "folder")
	if err := os.MkdirAll(folderDir, 0755); err != nil {
		t.Fatalf("mkdir folder: %v", err)
	}
	docPath := filepath.Join(folderDir, "doc")
	if err := os.WriteFile(docPath, []byte("one"), 0644); err != nil {
		t.Fatalf("write doc: %v", err)
	}

	// Backup #1 with relative target "folder".
	t.Chdir(realBase)
	arch1 := New(repo, fs.NewLocal(), Options{})
	snap1, _, _, err := arch1.Snapshot(ctx, []string{"folder"}, SnapshotOptions{Time: time.Now()})
	if err != nil {
		t.Fatalf("snap1: %v", err)
	}

	// Mutate folder/doc from "one" to "two" and report ONLY the canonical absolute path via FSEvents.
	if err := os.WriteFile(docPath, []byte("two-updated"), 0644); err != nil {
		t.Fatalf("mutate doc: %v", err)
	}
	dirtyIdx := fsevents.NewDirtyPathIndex([]fsevents.DirtyEntry{
		{Path: docPath, Flags: 0x00010000},
	})

	arch2 := New(repo, fs.NewLocal(), Options{FSEventsDirtyIndex: dirtyIdx})
	snap2, _, _, err := arch2.Snapshot(ctx, []string{"folder"}, SnapshotOptions{
		Time:           time.Now(),
		ParentSnapshot: snap1,
	})
	if err != nil {
		t.Fatalf("snap2: %v", err)
	}

	got := readArchivedFileBytes(t, ctx, repo, *snap2.Tree, "/folder/doc")
	if string(got) != "two-updated" {
		t.Fatalf("relative target missed daemon-recorded edit: got %q, want %q", string(got), "two-updated")
	}

	// Also test through a symlinked ancestor directory: linkBase -> realBase.
	linkParent := t.TempDir()
	linkBase := filepath.Join(linkParent, "link")
	if err := os.Symlink(realBase, linkBase); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	t.Chdir(linkBase)
	if err := os.WriteFile(docPath, []byte("three-via-symlink"), 0644); err != nil {
		t.Fatalf("mutate doc #2: %v", err)
	}
	arch3 := New(repo, fs.NewLocal(), Options{FSEventsDirtyIndex: dirtyIdx})
	snap3, _, _, err := arch3.Snapshot(ctx, []string{"folder"}, SnapshotOptions{
		Time:           time.Now(),
		ParentSnapshot: snap2,
	})
	if err != nil {
		t.Fatalf("snap3: %v", err)
	}
	got3 := readArchivedFileBytes(t, ctx, repo, *snap3.Tree, "/folder/doc")
	if string(got3) != "three-via-symlink" {
		t.Fatalf("symlinked relative target missed daemon-recorded edit: got %q, want %q", string(got3), "three-via-symlink")
	}
}
