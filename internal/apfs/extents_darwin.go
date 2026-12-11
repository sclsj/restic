//go:build darwin

package apfs

import (
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"syscall"
	"unsafe"
)

const (
	// macOS XNU lseek whence constants for APFS sparse hole / data discovery.
	seekHole = 3 // SEEK_HOLE
	seekData = 4 // SEEK_DATA

	// F_LOG2PHYS_EXT (65) maps a logical file offset to physical APFS disk offset + contiguous byte length.
	fLog2PhysExt = 65
)

// Darwin's <sys/fcntl.h> defines `struct log2phys` under `#pragma pack(4)` as 20 bytes:
//
//	[0:4]   uint32 l2p_flags
//	[4:12]  int64  l2p_contigbytes (input: max requested; output: actual contiguous bytes)
//	[12:20] int64  l2p_devoffset   (input: logical offset; output: physical disk offset)
type packedLog2Phys [20]byte

// QueryExtents inspects an open APFS file descriptor using SEEK_DATA / SEEK_HOLE
// and fcntl(F_LOG2PHYS_EXT) to enumerate sparse zero holes and physical disk extents.
// For a 128 GiB sparse VM image with 40 GiB allocated, HoleBytes == 88 GiB and those
// zero extents are never read, hashed, or uploaded.
func QueryExtents(f *os.File) (*ExtentMap, error) {
	return queryExtents(f,true)
}

// QueryLogicalExtents discovers only data and holes, not physical addresses.
func QueryLogicalExtents(f *os.File)(*ExtentMap,error){return queryExtents(f,false)}

func queryExtents(f *os.File,physical bool) (*ExtentMap, error) {
	var st syscall.Stat_t
	if err := syscall.Fstat(int(f.Fd()), &st); err != nil {
		return nil, fmt.Errorf("apfs: fstat failed: %w", err)
	}

	// Compressed or dataless files can have storage layouts that do not
	// describe the logical byte stream. Use the ordinary reader instead.
	const ufCompressed = 0x20
	const sfDataless = 0x40000000
	if st.Flags&(ufCompressed|sfDataless)!=0 {return nil,fmt.Errorf("apfs: transformed file requires logical reads")}
	size := st.Size
	if size<0 {return nil,fmt.Errorf("apfs: invalid file size")}
	em := &ExtentMap{
		DeviceID:    uint64(st.Dev),
		Inode:       st.Ino,
		LogicalSize: size,
	}
	if size == 0 {
		return em, nil
	}

	fd := int(f.Fd())
	start,err:=syscall.Seek(fd,0,io.SeekCurrent)
	if err!=nil{return nil,err}
	defer func() { _, _ = syscall.Seek(fd, start, io.SeekStart) }()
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

		if dataOff < pos || dataOff > size {return nil,fmt.Errorf("apfs: invalid SEEK_DATA result %d",dataOff)}
		if dataOff > pos {
			holeLen := dataOff - pos
			em.Extents = append(em.Extents, Extent{
				LogicalOffset: pos,
				Length:        holeLen,
				IsHole:        true,
			})
			em.HoleBytes += holeLen
		}

		if dataOff==size {break}
		holeOff, err := syscall.Seek(fd, dataOff, seekHole)
		if err != nil {
			return nil, fmt.Errorf("apfs: SEEK_HOLE at %d: %w", dataOff, err)
		}
		if holeOff > size {
			holeOff = size
		}

		if holeOff<=dataOff {return nil,fmt.Errorf("apfs: non-advancing SEEK_HOLE result %d",holeOff)}

		if !physical {
			em.Extents=append(em.Extents,Extent{LogicalOffset:dataOff,Length:holeOff-dataOff})
			em.AllocatedBytes+=holeOff-dataOff
			pos=holeOff
			continue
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
			if errno != 0 || contigBytes <= 0 || devOffset <= 0 {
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

	if err:=em.Validate();err!=nil {return nil,err}
	return em, nil
}
