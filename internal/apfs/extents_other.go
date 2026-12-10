//go:build !darwin

package apfs

import (
	"os"

	"github.com/restic/restic/internal/restic"
)

type Extent struct {
	LogicalOffset  int64 `json:"offset"`
	Length         int64 `json:"length"`
	PhysicalOffset int64 `json:"phys_offset,omitempty"`
	IsHole         bool  `json:"hole,omitempty"`
}

type ExtentMap struct {
	DeviceID       uint64
	Inode          uint64
	LogicalSize    int64
	AllocatedBytes int64
	HoleBytes      int64
	Extents        []Extent
}

func QueryExtents(_ *os.File) (*ExtentMap, error) {
	return nil, nil
}

type CachedExtentBlobs struct {
	BlobIDs []restic.ID
	Bytes   uint64
}

type CloneExtentCache struct {
	Hits  uint64
	Saved uint64
}

func NewCloneExtentCache() *CloneExtentCache { return &CloneExtentCache{} }
func (c *CloneExtentCache) Lookup(_ uint64, _, _ int64) (CachedExtentBlobs, bool) {
	return CachedExtentBlobs{}, false
}
func (c *CloneExtentCache) Record(_ uint64, _, _ int64, _ []restic.ID) {}
