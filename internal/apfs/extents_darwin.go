//go:build darwin

package apfs

import (
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"sync"
	"syscall"
	"unsafe"

	"github.com/restic/restic/internal/restic"
)

const (
	// macOS XNU lseek whence constants for APFS sparse hole / data discovery.
	seekHole = 3 // SEEK_HOLE
	seekData = 4 // SEEK_DATA

	// F_LOG2PHYS_EXT (65) maps a logical file offset to physical APFS disk offset + contiguous byte length.
	fLog2PhysExt = 65
)

// Darwin's <sys/fcntl.h> defines `struct log2phys` under `#pragma pack(4)` as 20 bytes:
//   [0:4]   uint32 l2p_flags
//   [4:12]  int64  l2p_contigbytes (input: max requested; output: actual contiguous bytes)
//   [12:20] int64  l2p_devoffset   (input: logical offset; output: physical disk offset)
type packedLog2Phys [20]byte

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

// QueryExtents inspects an open APFS file descriptor using SEEK_DATA / SEEK_HOLE
// and fcntl(F_LOG2PHYS_EXT) to enumerate sparse zero holes and physical disk extents.
// For a 128 GiB sparse VM image with 40 GiB allocated, HoleBytes == 88 GiB and those
// zero extents are never read, hashed, or uploaded.
func QueryExtents(f *os.File) (*ExtentMap, error) {
	var st syscall.Stat_t
	if err := syscall.Fstat(int(f.Fd()), &st); err != nil {
		return nil, fmt.Errorf("apfs: fstat failed: %w", err)
	}

	size := st.Size
	em := &ExtentMap{
		DeviceID:    uint64(st.Dev),
		Inode:       st.Ino,
		LogicalSize: size,
	}
	if size == 0 {
		return em, nil
	}

	fd := int(f.Fd())
	var pos int64

	for pos < size {
		dataOff, err := syscall.Seek(fd, pos, seekData)
		if err != nil {
			if err == syscall.ENXIO {
				// Remaining tail of file [pos, size) is an unallocated sparse hole.
				holeLen := size - pos
				em.Extents = append(em.Extents, Extent{
					LogicalOffset: pos,
					Length:        holeLen,
					IsHole:        true,
				})
				em.HoleBytes += holeLen
				break
			}
			return nil, fmt.Errorf("apfs: SEEK_DATA at %d: %w", pos, err)
		}

		if dataOff > pos {
			holeLen := dataOff - pos
			em.Extents = append(em.Extents, Extent{
				LogicalOffset: pos,
				Length:        holeLen,
				IsHole:        true,
			})
			em.HoleBytes += holeLen
		}

		holeOff, err := syscall.Seek(fd, dataOff, seekHole)
		if err != nil {
			return nil, fmt.Errorf("apfs: SEEK_HOLE at %d: %w", dataOff, err)
		}
		if holeOff > size {
			holeOff = size
		}

		// Subdivide the allocated data range [dataOff, holeOff) into contiguous physical
		// APFS extents via F_LOG2PHYS_EXT so APFS clonefile() shared blocks can be deduplicated.
		cur := dataOff
		for cur < holeOff {
			remaining := holeOff - cur
			var l2p packedLog2Phys
			binary.LittleEndian.PutUint32(l2p[0:4], 0)
			binary.LittleEndian.PutUint64(l2p[4:12], uint64(remaining))
			binary.LittleEndian.PutUint64(l2p[12:20], uint64(cur))
			_, _, errno := syscall.Syscall(syscall.SYS_FCNTL, uintptr(fd), uintptr(fLog2PhysExt), uintptr(unsafe.Pointer(&l2p[0])))
			contigBytes := int64(binary.LittleEndian.Uint64(l2p[4:12]))
			devOffset := int64(binary.LittleEndian.Uint64(l2p[12:20]))
			if errno != 0 || contigBytes <= 0 {
				// Fallback to single logical data extent if F_LOG2PHYS_EXT is unavailable.
				em.Extents = append(em.Extents, Extent{
					LogicalOffset: cur,
					Length:        remaining,
				})
				em.AllocatedBytes += remaining
				break
			}

			segLen := contigBytes
			if segLen > remaining {
				segLen = remaining
			}
			em.Extents = append(em.Extents, Extent{
				LogicalOffset:  cur,
				Length:         segLen,
				PhysicalOffset: devOffset,
			})
			em.AllocatedBytes += segLen
			cur += segLen
		}

		pos = holeOff
	}

	// Reset file offset to 0 for callers expecting sequential reads.
	_, _ = syscall.Seek(fd, 0, io.SeekStart)
	return em, nil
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
	mu      sync.RWMutex
	entries map[PhysicalExtentKey]CachedExtentBlobs
	Hits    uint64
	Saved   uint64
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
