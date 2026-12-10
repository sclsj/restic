package apfs

import (
	"encoding/json"
	"fmt"
	"sync"

	"github.com/restic/restic/internal/restic"
)

// Extent describes a contiguous logical range of a file on APFS.
type Extent struct {
	LogicalOffset  int64 `json:"offset"`
	Length         int64 `json:"length"`
	PhysicalOffset int64 `json:"phys_offset,omitempty"` // 0 when IsHole == true
	IsHole         bool  `json:"hole,omitempty"`
}

// ExtentMap summarizes an APFS file's allocated data extents and unallocated sparse holes.
type ExtentMap struct {
	DeviceID       uint64
	Inode          uint64
	LogicalSize    int64
	AllocatedBytes int64
	HoleBytes      int64
	Extents        []Extent
}

// ParseSparseExtents decodes a node's darwin.sparse_extents JSON attribute.
func ParseSparseExtents(raw json.RawMessage) ([]Extent, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var extents []Extent
	if err := json.Unmarshal(raw, &extents); err != nil {
		return nil, fmt.Errorf("apfs: decode darwin.sparse_extents: %w", err)
	}
	return extents, nil
}

// HasSparseHoles reports whether an extent table contains at least one unallocated zero hole.
func HasSparseHoles(extents []Extent) bool {
	for _, ext := range extents {
		if ext.IsHole && ext.Length > 0 {
			return true
		}
	}
	return false
}

// MapDataOffsetToLogical translates a sequential byte offset in the compacted non-hole
// chunk stream (node.Content) into the true logical file offset inside a sparse file.
// Because APFS sparse backup resets the CDC chunker at each allocated extent boundary,
// every blob in node.Content begins and ends inside a single non-hole Extent.
func MapDataOffsetToLogical(extents []Extent, dataOffset int64) (int64, error) {
	if dataOffset < 0 {
		return 0, fmt.Errorf("apfs: negative sparse data offset %d", dataOffset)
	}
	var consumed int64
	for _, ext := range extents {
		if ext.IsHole || ext.Length <= 0 {
			continue
		}
		if dataOffset < consumed+ext.Length {
			return ext.LogicalOffset + (dataOffset - consumed), nil
		}
		consumed += ext.Length
	}
	return 0, fmt.Errorf("apfs: sparse data offset %d exceeds allocated extent bytes %d", dataOffset, consumed)
}

// PhysicalExtentKey uniquely identifies an immutable physical extent inside a mounted APFS snapshot.
type PhysicalExtentKey struct {
	DeviceID       uint64
	PhysicalOffset int64
	Length         int64
}

// CachedExtentBlobs holds the restic chunk IDs produced for an already-processed physical extent.
type CachedExtentBlobs struct {
	BlobIDs []restic.ID
	Bytes   uint64
}

// CloneExtentCache deduplicates APFS clonefile() extents across files in O(extents).
// When a 2 GiB file is cloned via APFS Copy-on-Write and 2 blocks are mutated, all
// unmodified physical extents share identical (DeviceID, PhysicalOffset, Length) tuples
// inside the read-only APFS snapshot and are resolved directly without disk reads or hashing.
type CloneExtentCache struct {
	SnapshotDevice uint64
	mu             sync.RWMutex
	entries        map[PhysicalExtentKey]CachedExtentBlobs
	Hits           uint64
	Saved          uint64
}

func NewCloneExtentCache() *CloneExtentCache {
	return &CloneExtentCache{
		entries: make(map[PhysicalExtentKey]CachedExtentBlobs, 16384),
	}
}

func (c *CloneExtentCache) Lookup(dev uint64, physOff, length int64) (CachedExtentBlobs, bool) {
	if physOff <= 0 || length <= 0 {
		return CachedExtentBlobs{}, false
	}
	key := PhysicalExtentKey{DeviceID: dev, PhysicalOffset: physOff, Length: length}
	c.mu.RLock()
	val, ok := c.entries[key]
	c.mu.RUnlock()
	if ok {
		c.mu.Lock()
		c.Hits++
		c.Saved += uint64(length)
		c.mu.Unlock()
	}
	return val, ok
}

func (c *CloneExtentCache) Record(dev uint64, physOff, length int64, blobs []restic.ID) {
	if physOff <= 0 || length <= 0 || len(blobs) == 0 {
		return
	}
	copied := make([]restic.ID, len(blobs))
	copy(copied, blobs)
	key := PhysicalExtentKey{DeviceID: dev, PhysicalOffset: physOff, Length: length}
	c.mu.Lock()
	c.entries[key] = CachedExtentBlobs{BlobIDs: copied, Bytes: uint64(length)}
	c.mu.Unlock()
}
