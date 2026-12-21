package fsevents

import (
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

const (
	// macOS 12 APFS Data volume prefix stripped when matching snapshot paths against firmlinks.
	apfsDataVolumePrefix = "/System/Volumes/Data"

	// Cross-platform copy of kFSEventStreamEventFlagItemRenamed (0x00000800) so renamed
	// directories always force recursive subtree scanning.
	flagItemRenamedBit uint32 = 0x00000800
	flagMustScanBit    uint32 = 0x00000001
	flagItemIsDirBit   uint32 = 0x00020000
)

// DirtyPathIndex indexes coalesced FSEvents dirty paths so the restic archiver can
// safely reuse unchanged parent directory subtrees without walking clean directories.
type DirtyPathIndex struct {
	// dirtyExact holds normalized paths directly flagged by FSEvents.
	dirtyExact map[string]struct{}
	// ancestors holds every ancestor directory leading to a dirty path.
	ancestors map[string]struct{}
	// deepScanDirs holds directories whose entire subtree must be scanned (e.g. MustScanSubDirs or directory renames).
	deepScanDirs map[string]struct{}
	// entryCount tracks total dirty entries loaded.
	entryCount int
}

// NewDirtyPathIndex builds an index from FSEvents DirtyEntry records (either fine-grained
// live daemon events or coarse folder-level events replayed from macOS /.fseventsd).
// Empty entries means zero filesystem mutations occurred since the last cursor,
// allowing clean parent subtrees to be reused immediately.
func NewDirtyPathIndex(entries []DirtyEntry) *DirtyPathIndex {
	idx := &DirtyPathIndex{
		dirtyExact: make(map[string]struct{}, len(entries)*2),
		ancestors:  make(map[string]struct{}, len(entries)*6),

		deepScanDirs: make(map[string]struct{}, len(entries)),
	}

	for _, e := range entries {
		idx.addEntry(e)
	}
	return idx
}

func (idx *DirtyPathIndex) addEntry(e DirtyEntry) {
	idx.entryCount++
	addPath := func(norm string, mustScanSubDirs bool) {
		norm = dirtyPathKey(norm)
		if norm == "" {
			return
		}
		idx.dirtyExact[norm] = struct{}{}
		if mustScanSubDirs {
			idx.deepScanDirs[norm] = struct{}{}
		}
		// Mark every ancestor directory from norm up to "/" as needing traversal.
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

	if !filepath.IsAbs(e.Path) {
		// Invalid or unlocatable events cannot certify any subtree.
		addPath("/", true)
		return
	}
	norm := dirtyPathKey(normalizeSnapPath(e.Path))
	// Treat both explicit MustScanSubDirs and ItemRenamed as recursive subtree scans
	// so moved/renamed directories never leave stale or missing descendants.
	mustScan := e.MustScanSubDirs || (e.Flags&(flagMustScanBit|flagItemRenamedBit|flagItemIsDirBit) != 0)
	addPath(norm, mustScan)

	// macOS 12 APFS firmlink normalization: CoreServices may report events under
	// "/System/Volumes/Data/Users/..." while restic archives "/Users/..." (or vice versa).
	// Indexing both forms guarantees clean-subtree checks never miss firmlinked mutations.
	if norm == dirtyPathKey(apfsDataVolumePrefix) || norm == "/" {
		addPath("/", true)
	} else if strings.HasPrefix(norm, dirtyPathKey(apfsDataVolumePrefix)+"/") {
		stripped := strings.TrimPrefix(norm, dirtyPathKey(apfsDataVolumePrefix))
		addPath(stripped, mustScan)
	} else if norm != "/" {
		addPath(apfsDataVolumePrefix+norm, mustScan)
	}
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
	if norm == "" || norm == "/" || dirtyPathKey(norm) == dirtyPathKey(apfsDataVolumePrefix) {
		// Always traverse synthetic root and Data volume root so explicit targets are checked cleanly.
		return false
	}

	// Fold only for invalidation, never to establish watch coverage.
	// Collisions on a case-sensitive volume only cause extra traversal.
	norm = dirtyPathKey(norm)

	// If snPath itself or any descendant is dirty, we cannot skip it.
	if _, ok := d.ancestors[norm]; ok {
		return false
	}
	if _, ok := d.dirtyExact[norm]; ok {
		return false
	}

	// If any ancestor triggered MustScanSubDirs (e.g. directory rename or kernel drop),
	// every directory under that prefix must be scanned.
	// A recursive invalidation intersects this path exactly when one of its
	// ancestors (including itself and the root) is in the recursive set.
	// Cost is proportional to path depth, not the number of dirty events.
	for cur := norm; ; cur = path.Dir(cur) {
		if _, ok := d.deepScanDirs[cur]; ok {
			return false
		}
		if cur == "/" || path.Dir(cur) == cur {
			break
		}
	}

	return true
}

// dirtyPathKey widens invalidation to possible equivalent Unicode and case spellings.
func dirtyPathKey(p string) string {
	return norm.NFD.String(cases.Fold().String(norm.NFD.String(p)))
}

func normalizeSnapPath(p string) string {

	if p == "" {
		return ""
	}
	p = filepath.ToSlash(p)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	p = path.Clean(p)
	for _, alias := range []string{"/tmp", "/var", "/etc"} {
		if strings.EqualFold(p, alias) || (len(p) > len(alias) && strings.EqualFold(p[:len(alias)], alias) && p[len(alias)] == '/') {
			return "/private" + p
		}
	}
	return p
}

// CursorState persists the committed FSEvents cursor along with the macOS volume UUID
// and parent snapshot binding so reboots, volume reformats, and stale cursors are safely detected.
// BaselineVersion invalidates certificates produced under older safety rules.
const BaselineVersion = 5

type CursorState struct {
	BaselineVersion  int       `json:"baseline_version,omitempty"`
	Selection        string    `json:"selection,omitempty"`
	EventID          uint64    `json:"event_id"`
	VolumeUUID       string    `json:"volume_uuid,omitempty"`
	SnapshotID       string    `json:"snapshot_id,omitempty"`
	SnapshotTime     time.Time `json:"snapshot_time,omitempty"`
	Mode             string    `json:"mode,omitempty"`
	Incomplete       bool      `json:"incomplete,omitempty"`
	APFSSnapshotName string    `json:"apfs_snapshot_name,omitempty"`
	APFSSnapshotUUID string    `json:"apfs_snapshot_uuid,omitempty"`
	UpdatedAt        time.Time `json:"updated_at,omitempty"`
}

// LoadCursorState reads the persisted CursorState for a repository.
// Returns a zero CursorState when missing or corrupt (backward compatible with legacy event_id-only files).
func LoadCursorState(cursorPath string) CursorState {
	raw, err := os.ReadFile(cursorPath)
	if err != nil {
		return CursorState{}
	}
	var st CursorState
	if err := json.Unmarshal(raw, &st); err != nil {
		return CursorState{}
	}
	return st
}

// SaveCursorState atomically persists the committed CursorState after a clean backup.
func SaveCursorState(cursorPath string, st CursorState) error {
	if err := os.MkdirAll(filepath.Dir(cursorPath), 0700); err != nil {
		return fmt.Errorf("fsevents: mkdir cursor dir: %w", err)
	}
	if st.UpdatedAt.IsZero() {
		st.UpdatedAt = time.Now().UTC()
	}
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(cursorPath), ".restic-fsevents-cursor-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(raw); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), cursorPath)
}

// LoadCursor reads the last committed FSEvents EventID for a repository.
// Returns 0 when no cursor exists yet (indicating a baseline scan is required).
func LoadCursor(cursorPath string) uint64 {
	return LoadCursorState(cursorPath).EventID
}

// SaveCursor atomically persists the committed FSEvents EventID after a clean backup.
func SaveCursor(cursorPath string, eventID uint64) error {
	return SaveCursorState(cursorPath, CursorState{EventID: eventID})
}
