package apfs

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// NativeChanges is a supplemental set of invalidations. A missing ID cannot establish that a file is unchanged.
type NativeChanges struct {
	IDs                             map[uint64]struct{}
	Pages, Added, Modified, Deleted int
}

type nativeRecord struct {
	id   uint64
	kind byte
}
type nativePage func(uint64) ([]nativeRecord, uint64, error)

const nativeBatch = 1000
const maxNativeIDs = 1 << 20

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
	result := &NativeChanges{IDs: make(map[uint64]struct{})}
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
		if len(rows) > nativeBatch || len(result.IDs)+len(rows) > maxNativeIDs {
			return nil, fmt.Errorf("APFS change set exceeds limits")
		}
		result.Pages++
		for _, r := range rows {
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
			result.IDs[r.id] = struct{}{}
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
