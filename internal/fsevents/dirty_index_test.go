package fsevents

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDirtyPathIndexSubtreeSkipping(t *testing.T) {
	// Scenario: one file changed in /Users/alice/Projects/app/main.go,
	// and /Users/alice/Downloads had MustScanSubDirs (e.g. directory rename/drop).
	idx := NewDirtyPathIndex([]DirtyEntry{
		{Path: "/Users/alice/Projects/app/main.go", Flags: 0x00010000},
		{Path: "/Users/alice/Downloads", MustScanSubDirs: true},
	})

	if idx.EntryCount() != 2 {
		t.Fatalf("expected EntryCount=2, got %d", idx.EntryCount())
	}

	// Root and ancestors of dirty paths must NOT be skipped.
	mustWalk := []string{
		"/",
		"/Users",
		"/Users/alice",
		"/Users/alice/Projects",
		"/Users/alice/Projects/app",
		"/Users/alice/Projects/app/main.go",
		"/Users/alice/Downloads",
		"/Users/alice/Downloads/subdir",
		"/Users/alice/Downloads/subdir/deep",
	}
	for _, p := range mustWalk {
		if idx.ShouldSkipDir(p) {
			t.Fatalf("expected ShouldSkipDir(%q) == false (must traverse)", p)
		}
	}

	// Clean sibling directories MUST be skipped without readdir().
	mustSkip := []string{
		"/Users/alice/Documents",
		"/Users/alice/Pictures/2026",
		"/Users/alice/Projects/other-repo",
		"/Users/bob",
		"/Applications",
	}
	for _, p := range mustSkip {
		if !idx.ShouldSkipDir(p) {
			t.Fatalf("expected ShouldSkipDir(%q) == true (clean subtree)", p)
		}
	}

	// Empty dirty list (no mutations since cursor): every non-root dir is clean.
	emptyIdx := NewDirtyPathIndex(nil)
	if emptyIdx.ShouldSkipDir("/") {
		t.Fatal("root '/' must never be skipped")
	}
	if !emptyIdx.ShouldSkipDir("/Users/alice/Documents") {
		t.Fatal("expected clean directory skip when 0 dirty paths exist")
	}

	// Nil DirtyPathIndex must never skip anything.
	var nilIdx *DirtyPathIndex
	if nilIdx.ShouldSkipDir("/Users/alice/Documents") {
		t.Fatal("nil DirtyPathIndex must return false")
	}
}

func TestFSEventsCursorPersistenceRoundTrip(t *testing.T) {
	dir := t.TempDir()
	cursorPath := filepath.Join(dir, "sub", "fsevents-cursor.json")

	// Missing cursor returns 0 (baseline required).
	if got := LoadCursor(cursorPath); got != 0 {
		t.Fatalf("expected 0 for missing cursor, got %d", got)
	}

	if err := SaveCursor(cursorPath, 987654321); err != nil {
		t.Fatalf("SaveCursor: %v", err)
	}
	if got := LoadCursor(cursorPath); got != 987654321 {
		t.Fatalf("LoadCursor round-trip: got %d, want 987654321", got)
	}

	// Corrupt cursor file degrades safely to 0 (baseline scan).
	if err := os.WriteFile(cursorPath, []byte("{corrupt"), 0600); err != nil {
		t.Fatalf("corrupt cursor write: %v", err)
	}
	if got := LoadCursor(cursorPath); got != 0 {
		t.Fatalf("expected 0 on corrupt cursor file, got %d", got)
	}
}

func TestDirtyIndexRejectsUnknownAndDirectoryEvents(t *testing.T) {
	for _, event := range []DirtyEntry{{Path:""},{Path:"relative/path"},{Path:"/system/volumes/data"}} {
		if NewDirtyPathIndex([]DirtyEntry{event}).ShouldSkipDir("/Users/alice/documents") {
			t.Fatalf("unknown or volume-root event allowed reuse: %+v",event)
		}
	}
	idx:=NewDirtyPathIndex([]DirtyEntry{{Path:"/system/volumes/data/Users/alice/folder",Flags:flagItemIsDirBit}})
	if idx.ShouldSkipDir("/Users/alice/folder/descendant") {t.Fatal("directory event did not invalidate descendants")}
	if !idx.ShouldSkipDir("/Users/alice/other") {t.Fatal("unrelated subtree unnecessarily invalidated")}
}
