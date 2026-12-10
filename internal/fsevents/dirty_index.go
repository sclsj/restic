package fsevents

import (
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// DirtyPathIndex indexes coalesced FSEvents dirty paths so the restic archiver can
// safely reuse unchanged parent directory subtrees without walking clean directories.
type DirtyPathIndex struct {
	// dirtyExact holds normalized paths directly flagged by FSEvents.
	dirtyExact map[string]struct{}
	// ancestors holds every ancestor directory leading to a dirty path.
	ancestors map[string]struct{}
	// deepScanDirs holds directories whose entire subtree must be scanned (e.g. MustScanSubDirs).
	deepScanDirs []string
	// entryCount tracks total dirty entries loaded.
	entryCount int
}

// NewDirtyPathIndex builds an index from FSEvents daemon DirtyEntry records.
// Empty entries means zero filesystem mutations occurred since the last cursor,
// allowing clean parent subtrees to be reused immediately.
func NewDirtyPathIndex(entries []DirtyEntry) *DirtyPathIndex {
	idx := &DirtyPathIndex{
		dirtyExact: make(map[string]struct{}, len(entries)),
		ancestors:  make(map[string]struct{}, len(entries)*4),
		entryCount: len(entries),
	}

	for _, e := range entries {
		norm := normalizeSnapPath(e.Path)
		if norm == "" {
			continue
		}
		idx.dirtyExact[norm] = struct{}{}
		if e.MustScanSubDirs {
			idx.deepScanDirs = append(idx.deepScanDirs, norm)
		}
		// Mark every ancestor directory from parent up to "/" as needing traversal.
		cur := norm
		for {
			idx.ancestors[cur] = struct{}{}
			if cur == "/" {
				break
			}
			parent := path.Dir(cur)
			if parent == cur {
				break
			}
			cur = parent
		}
	}

	return idx
}

// EntryCount returns the number of dirty entries recorded in this index.
func (d *DirtyPathIndex) EntryCount() int {
	if d == nil {
		return 0
	}
	return d.entryCount
}

// ShouldSkipDir reports true when the directory at snPath has NO dirty events
// inside it, is NOT an ancestor of any dirty path, and is NOT inside any
// MustScanSubDirs dirty ancestor. When true, the archiver may reuse the parent
// snapshot's Subtree ID directly without readdir() or descending into snPath.
func (d *DirtyPathIndex) ShouldSkipDir(snPath string) bool {
	if d == nil {
		return false
	}
	norm := normalizeSnapPath(snPath)
	if norm == "" || norm == "/" {
		// Always traverse synthetic root so explicit targets are checked cleanly.
		return false
	}

	// If snPath itself or any descendant is dirty, we cannot skip it.
	if _, ok := d.ancestors[norm]; ok {
		return false
	}
	if _, ok := d.dirtyExact[norm]; ok {
		return false
	}

	// If any ancestor triggered MustScanSubDirs (e.g. directory rename or kernel drop),
	// every directory under that prefix must be scanned.
	for _, prefix := range d.deepScanDirs {
		if prefix == "/" || norm == prefix || strings.HasPrefix(norm, prefix+"/") {
			return false
		}
	}

	return true
}

func normalizeSnapPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	p = filepath.ToSlash(p)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return path.Clean(p)
}

type cursorFileState struct {
	EventID uint64 `json:"event_id"`
}

// LoadCursor reads the last committed FSEvents cursor for a repository.
// Returns 0 when no cursor exists yet (indicating a baseline scan is required).
func LoadCursor(cursorPath string) uint64 {
	raw, err := os.ReadFile(cursorPath)
	if err != nil {
		return 0
	}
	var st cursorFileState
	if err := json.Unmarshal(raw, &st); err != nil {
		return 0
	}
	return st.EventID
}

// SaveCursor atomically persists the committed FSEvents cursor after a clean backup.
func SaveCursor(cursorPath string, eventID uint64) error {
	if err := os.MkdirAll(filepath.Dir(cursorPath), 0700); err != nil {
		return fmt.Errorf("fsevents: mkdir cursor dir: %w", err)
	}
	raw, err := json.Marshal(cursorFileState{EventID: eventID})
	if err != nil {
		return err
	}
	tmp := cursorPath + ".tmp"
	if err := os.WriteFile(tmp, raw, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, cursorPath)
}
