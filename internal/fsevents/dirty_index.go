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

var dataVolumeKey = dirtyPathKey(apfsDataVolumePrefix)

// DirtyPathIndex holds the dirty paths and all their ancestors. Membership
// means traversal is required. A true value also covers every descendant.
type DirtyPathIndex struct {
	paths      map[string]bool
	entryCount int
}

func newDirtyPathIndex(count int) *DirtyPathIndex {
	return &DirtyPathIndex{paths: make(map[string]bool, count*2)}
}

func NewDirtyPathIndex(entries []DirtyEntry) *DirtyPathIndex {
	idx := newDirtyPathIndex(len(entries))
	for _, e := range entries {
		idx.addEntry(e)
	}
	return idx
}

func (idx *DirtyPathIndex) addEntry(e DirtyEntry) {
	idx.entryCount++
	// Inputs are already folded. A previously seen ancestor guarantees
	// that its ancestors were also visited, even for a later upgrade to deep.
	addPath := func(p string, deep bool) {
		for {
			old, exists := idx.paths[p]
			if !exists || (deep && !old) {
				idx.paths[p] = deep
			}
			if exists || p == "/" {
				break
			}
			p = path.Dir(p)
			deep = false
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
	if norm == dataVolumeKey || norm == "/" {
		addPath("/", true)
	} else if strings.HasPrefix(norm, dataVolumeKey+"/") {
		stripped := strings.TrimPrefix(norm, dataVolumeKey)
		addPath(stripped, mustScan)
	} else if norm != "/" {
		addPath(dataVolumeKey+norm, mustScan)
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
	norm := dirtyPathKey(normalizeSnapPath(snPath))
	if norm == "" || norm == "/" || norm == dataVolumeKey {
		return false
	}
	if _, ok := d.paths[norm]; ok {
		return false
	}
	for cur := path.Dir(norm); ; cur = path.Dir(cur) {
		if d.paths[cur] {
			return false
		}
		if cur == "/" {
			return true
		}
	}
}

// dirtyPathKey widens invalidation to possible equivalent Unicode and case spellings.
func dirtyPathKey(p string) string {
	for i := 0; i < len(p); i++ {
		if p[i] >= 0x80 {
			return norm.NFD.String(cases.Fold().String(norm.NFD.String(p)))
		}
	}
	return strings.ToLower(p)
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
