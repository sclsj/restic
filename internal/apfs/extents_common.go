package apfs

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"io"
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

// PhysicalExtentKey identifies a candidate cache entry, not proof of logical content identity.
type PhysicalExtentKey struct {
	DeviceID       uint64
	PhysicalOffset int64
	Length         int64
}

// CachedExtentBlobs holds the restic chunk IDs produced for an already-processed physical extent.
type CachedExtentBlobs struct {
	BlobIDs []restic.ID
	Bytes   uint64
	Digest  restic.ID
}

// CloneExtentCache uses physical mappings as hints. Every hit verifies logical
// bytes using SHA-256, independent of APFS compression/encryption/mapping
// semantics. It can save chunking work but does not skip reading data.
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

// Validate checks that the map exactly partitions the logical file without
// overlapping, skipping, or overflowing any range.
func (em *ExtentMap) Validate() error {
	if em==nil || em.LogicalSize<0 {return fmt.Errorf("apfs: invalid extent map")}
	var pos,data,hole int64
	for _,e:=range em.Extents {
		if e.LogicalOffset!=pos || e.Length<=0 || e.Length>em.LogicalSize-pos ||
			e.PhysicalOffset<0 || (e.IsHole && e.PhysicalOffset!=0) {
			return fmt.Errorf("apfs: invalid extent at offset %d",pos)
		}
		pos+=e.Length
		if e.IsHole {hole+=e.Length} else {data+=e.Length}
	}
	if pos!=em.LogicalSize || data!=em.AllocatedBytes || hole!=em.HoleBytes {
		return fmt.Errorf("apfs: incomplete extent coverage")
	}
	return nil
}

func (c *CloneExtentCache) LookupVerified(ctx context.Context,dev uint64,physOff,length int64,r io.Reader) (CachedExtentBlobs,bool) {
	if dev==0 || c.SnapshotDevice!=dev || physOff<=0 || length<=0 || r==nil {return CachedExtentBlobs{},false}
	key:=PhysicalExtentKey{DeviceID:dev,PhysicalOffset:physOff,Length:length}
	c.mu.RLock()
	val,ok:=c.entries[key]
	c.mu.RUnlock()
	if !ok {return CachedExtentBlobs{},false}
	h:=sha256.New()
	buf:=make([]byte,128*1024)
	for left:=length;left>0; {
		if ctx.Err()!=nil {return CachedExtentBlobs{},false}
		n:=min(left,int64(len(buf)))
		if _,err:=io.ReadFull(r,buf[:n]);err!=nil {return CachedExtentBlobs{},false}
		_,_=h.Write(buf[:n])
		left-=n
	}
	var digest restic.ID
	copy(digest[:],h.Sum(nil))
	if digest!=val.Digest {return CachedExtentBlobs{},false}
	val.BlobIDs=append([]restic.ID(nil),val.BlobIDs...)
	c.mu.Lock()
	c.Hits++
	c.Saved+=uint64(length)
	c.mu.Unlock()
	return val,true
}

func (c *CloneExtentCache) RecordVerified(dev uint64,physOff,length int64,blobs []restic.ID,digest restic.ID) {
	if dev==0 || c.SnapshotDevice!=dev || physOff<=0 || length<=0 || len(blobs)==0 || digest.IsNull() {return}
	for _,id:=range blobs {if id.IsNull(){return}}
	key:=PhysicalExtentKey{DeviceID:dev,PhysicalOffset:physOff,Length:length}
	c.mu.Lock()
	c.entries[key]=CachedExtentBlobs{BlobIDs:append([]restic.ID(nil),blobs...),Bytes:uint64(length),Digest:digest}
	c.mu.Unlock()
}
