package apfs

import (
	"encoding/json"
	"fmt"

	"github.com/restic/restic/internal/restic"
)

// LogicalSegment is a contiguous range of a legacy sparse file. BlobIndex -1
// denotes implicit zeros. Other indices refer to node.Content in stored order.
type LogicalSegment struct {
	Offset uint64
	Length uint64
	BlobIndex int
}

// LegacySparseLayout validates the entire logical address space and the exact
// lengths of its stored blobs before a reader writes or returns any bytes.
// Old sparse backups reset the chunker at every allocated extent boundary.
func LegacySparseLayout(raw json.RawMessage, size uint64, blobs restic.IDs, lookup func(restic.BlobHandle) (uint, bool)) ([]LogicalSegment, error) {
	extents, err := ParseSparseExtents(raw)
	if err != nil {
		return nil, err
	}
	if len(extents) == 0 && size != 0 {
		return nil, fmt.Errorf("apfs: missing legacy sparse extents")
	}
	var segments []LogicalSegment
	var pos uint64
	i := 0
	for _, ext := range extents {
		if ext.LogicalOffset < 0 || ext.Length <= 0 || uint64(ext.LogicalOffset) != pos || uint64(ext.Length) > size-pos {
			return nil, fmt.Errorf("apfs: invalid sparse extent at logical offset %d", pos)
		}
		left := uint64(ext.Length)
		if ext.IsHole {
			segments = append(segments, LogicalSegment{Offset: pos, Length: left, BlobIndex: -1})
			pos += left
			continue
		}
		for left > 0 {
			if i >= len(blobs) {
				return nil, fmt.Errorf("apfs: missing data blob at logical offset %d", pos)
			}
			n, found := lookup(restic.BlobHandle{Type: restic.DataBlob, ID: blobs[i]})
			if !found || n == 0 || uint64(n) > left {
				return nil, fmt.Errorf("apfs: missing or invalid blob %d at logical offset %d", i, pos)
			}
			segments = append(segments, LogicalSegment{Offset: pos, Length: uint64(n), BlobIndex: i})
			pos += uint64(n)
			left -= uint64(n)
			i++
		}
	}
	if pos != size || i != len(blobs) {
		return nil, fmt.Errorf("apfs: sparse layout covers %d of %d bytes and %d of %d blobs", pos, size, i, len(blobs))
	}
	return segments, nil
}
