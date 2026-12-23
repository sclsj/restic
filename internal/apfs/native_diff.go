package apfs

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/restic/restic/internal/fsevents"
)

// NativeDiffStats describes acquisition, before backup exclusions or repository checks.
type NativeDiffStats struct {
	EarlierXID uint64 `json:"earlier_xid"`
	LaterXID   uint64 `json:"later_xid"`
	Pages      int    `json:"pages"`
	Added      int    `json:"added"`
	Modified   int    `json:"modified"`
	Deleted    int    `json:"deleted"`
	Unresolved int    `json:"unresolved"`
	ExtraLinks int    `json:"extra_links"`
	Paths      int    `json:"paths"`
	Digest     string `json:"sequence_sha256"`
}

// A missing name disables all directory pruning. In that case every visible
// regular file is checked against the complete set of changed object IDs.
type NativePlan struct {
	Stats   NativeDiffStats
	Entries []fsevents.DirtyEntry
	WalkIDs map[uint64]struct{}
}

type nativeRecord struct {
	id   uint64
	kind byte
}
type nativePage func(uint64) ([]nativeRecord, uint64, error)
type nativeName struct {
	path string
	dir  bool
}
type nativeLookup func(context.Context, int, uint64) ([]nativeName, error)

const (
	nativeBatch        = 1000
	maxNativeIDs       = 1 << 20
	maxNativePathBytes = 96 << 20
	maxNativeLinks     = 65536
)

func nativeXIDs(raw []byte, old, new *SnapshotHandle) (uint64, uint64, error) {
	var list struct {
		Snapshots []struct {
			SnapshotName, SnapshotUUID string
			SnapshotXID                uint64
		}
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return 0, 0, err
	}
	var a, b uint64
	seen := make(map[uint64]bool)
	for _, s := range list.Snapshots {
		if s.SnapshotXID == 0 || seen[s.SnapshotXID] {
			return 0, 0, fmt.Errorf("missing or duplicate APFS XID")
		}
		seen[s.SnapshotXID] = true
		if s.SnapshotName == new.Name && strings.EqualFold(s.SnapshotUUID, new.UUID) {
			b = s.SnapshotXID
		}
		if old != nil && s.SnapshotName == old.Name && strings.EqualFold(s.SnapshotUUID, old.UUID) {
			a = s.SnapshotXID
		}
	}
	if b == 0 || (old != nil && (a == 0 || a >= b || strings.EqualFold(old.UUID, new.UUID))) {
		return 0, 0, fmt.Errorf("unverified or unordered native snapshot pair")
	}
	return a, b, nil
}

// Do not return a prefix, even when an error occurs on the final page.
func buildNativePlan(ctx context.Context, earlier, later uint64, page nativePage, lookup nativeLookup, markers bool) (*NativePlan, error) {
	if earlier == 0 || earlier >= later {
		return nil, fmt.Errorf("invalid native XID order")
	}
	plan := &NativePlan{Stats: NativeDiffStats{EarlierXID: earlier, LaterXID: later}}
	ids := make(map[uint64]struct{})
	paths := make(map[string]bool)
	used := 0
	mark := func(p string, deep bool) error {
		if !utf8.ValidString(p) || strings.IndexByte(p, 0) >= 0 || filepath.Clean(p) != p || !(p == DefaultDataVolume || strings.HasPrefix(p, DefaultDataVolume+"/")) {
			return fmt.Errorf("invalid native change path")
		}
		// The archiver always lists the explicit Data root. Adding it to the
		// generic event index would turn a shallow invalidation into a full read.
		if p == DefaultDataVolume && !deep {
			return nil
		}
		if _, ok := paths[p]; !ok {
			used += len(p)
			if used > maxNativePathBytes || len(paths) >= maxNativeIDs {
				return fmt.Errorf("native changed path budget exceeded")
			}
		}
		paths[p] = paths[p] || deep
		return nil
	}
	var cursor, last uint64
	digest := sha256.New()
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		rows, next, err := page(cursor)
		if err != nil {
			return nil, err
		}
		plan.Stats.Pages++
		if len(rows) > nativeBatch || (len(rows) == nativeBatch && next <= cursor) {
			return nil, fmt.Errorf("invalid native diff page or cursor")
		}
		for _, r := range rows {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if r.id <= last || len(ids) >= maxNativeIDs {
				return nil, fmt.Errorf("unsorted, repeated or excessive native IDs")
			}
			last = r.id
			ids[r.id] = struct{}{}
			var packed [9]byte
			binary.LittleEndian.PutUint64(packed[:], r.id)
			packed[8] = r.kind
			digest.Write(packed[:])
			switch r.kind {
			case 1:
				plan.Stats.Added++
			case 2:
				plan.Stats.Modified++
			case 3:
				plan.Stats.Deleted++
			default:
				return nil, fmt.Errorf("unknown native change kind %d", r.kind)
			}
			var views [2][]nativeName
			missing := false
			for side := range views {
				if (side == 0 && r.kind == 1) || (side == 1 && r.kind == 3) {
					continue
				}
				names, err := lookup(ctx, side, r.id)
				if err != nil {
					return nil, err
				}
				views[side] = names
				if len(names) == 0 {
					missing = true
				}
				if len(names) > 1 {
					plan.Stats.ExtraLinks += len(names) - 1
				}
			}
			if missing {
				plan.Stats.Unresolved++
			}
			for side, names := range views {
				for _, n := range names {
					// A moved directory can contain unchanged inodes at completely new paths.
					deep := n.dir && (len(views[1-side]) != 1 || views[1-side][0] != n)
					if err := mark(n.path, deep); err != nil {
						return nil, err
					}
					if markers && strings.EqualFold(filepath.Base(n.path), "CACHEDIR.TAG") {
						if err := mark(filepath.Dir(n.path), true); err != nil {
							return nil, err
						}
					}
				}
			}
		}
		if len(rows) < nativeBatch {
			break
		}
		if next != last {
			return nil, fmt.Errorf("native resume cursor differs from last ID")
		}
		cursor = next
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	plan.Stats.Digest = fmt.Sprintf("%x", digest.Sum(nil))
	plan.Stats.Paths = len(paths)
	if plan.Stats.Unresolved != 0 {
		plan.WalkIDs = ids
		return plan, nil
	}
	plan.Entries = make([]fsevents.DirtyEntry, 0, len(paths))
	for p, deep := range paths {
		plan.Entries = append(plan.Entries, fsevents.DirtyEntry{Path: p, MustScanSubDirs: deep})
	}
	return plan, nil
}

func nativeAliases(ctx context.Context, primary nativeName, count uint64, next func(uint64) (uint64, nativeName, error), id uint64) ([]nativeName, error) {
	if count < 2 || count > maxNativeLinks {
		return nil, fmt.Errorf("invalid native link count")
	}
	seen := make(map[string]bool)
	links := make(map[uint64]bool)
	var names []nativeName
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		link, n, err := next(id)
		if err != nil {
			return nil, err
		}
		if link == 0 {
			break
		}
		if uint64(len(names)) >= count || seen[n.path] || links[link] || n.dir {
			return nil, fmt.Errorf("ambiguous native link enumeration")
		}
		seen[n.path] = true
		links[link] = true
		names = append(names, n)
		id = link
	}
	if uint64(len(names)) != count || !seen[primary.path] {
		return nil, fmt.Errorf("incomplete native link enumeration")
	}
	return names, nil
}

// Private request layouts are version-specific. A successful diagnostic
// validates the ABI on that build, not the completeness of the change set.
func nativeBuildAllowed(build string, inspectOnly bool) bool {
	switch build {
	case "21G651":
		return true
	case "24H241", "25G342":
		return inspectOnly
	default:
		return false
	}
}
