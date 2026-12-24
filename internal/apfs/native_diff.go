package apfs

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
)

// NativeChanges is a supplemental set of invalidations. A missing ID cannot establish that a file is unchanged.
type NativeChanges struct {
	blocks                          [][]uint64
	Pages, Added, Modified, Deleted int
}

type nativeRecord struct {
	id   uint64
	kind byte
}
type nativePage func(uint64) ([]nativeRecord, uint64, error)

const nativeBatch = 1000

// Keep at most 4,096,000 IDs in full 1,000-ID blocks (31.25 MiB of uint64 payload).
// The kernel returns increasing IDs. Preserve that order instead of allocating a hash table per backup.
const maxNativeIDs = 4096 * nativeBatch

func (c *NativeChanges) Count() int { return c.Added + c.Modified + c.Deleted }

// Contains checks page boundaries first, then performs one binary search in the candidate page.
func (c *NativeChanges) Contains(inode uint64) bool {
	i := sort.Search(len(c.blocks), func(i int) bool {
		page := c.blocks[i]
		return page[len(page)-1] >= inode
	})
	if i == len(c.blocks) {
		return false
	}
	_, found := slices.BinarySearch(c.blocks[i], inode)
	return found
}

func nativeBuildAllowed(build string) bool {
	switch build {
	case "21G651", "24H241", "25G342":
		return true
	}
	return false
}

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

// Never expose a partial result, including when a later page fails or cancellation arrives during a blocking call.
func collectNative(ctx context.Context, page nativePage) (*NativeChanges, error) {
	result := &NativeChanges{}
	var cursor, last uint64
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		rows, next, err := page(cursor)
		if err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(rows) > nativeBatch || result.Count()+len(rows) > maxNativeIDs {
			return nil, fmt.Errorf("APFS change set exceeds limits")
		}
		result.Pages++
		block := make([]uint64, len(rows))
		for i, r := range rows {
			if r.id <= last {
				return nil, fmt.Errorf("invalid APFS object order")
			}
			last = r.id
			switch r.kind {
			case 1:
				result.Added++
			case 2:
				result.Modified++
			case 3:
				result.Deleted++
			default:
				return nil, fmt.Errorf("unknown APFS change type %d", r.kind)
			}
			block[i] = r.id
		}
		if len(block) > 0 {
			result.blocks = append(result.blocks, block)
		}
		if len(rows) < nativeBatch {
			return result, nil
		}
		if next != last || next <= cursor {
			return nil, fmt.Errorf("invalid APFS continuation cursor")
		}
		cursor = next
	}
}
