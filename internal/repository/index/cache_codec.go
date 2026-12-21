package index

import (
	"encoding/binary"
	"math"
	"slices"

	"github.com/restic/restic/internal/restic"
)

// The local cache stores a single decoded file. No hash table links, seeds,
// native structs or repository keys are serialized. Preserve pack order,
// duplicate entries, both blob types and all four location fields.
const MaxCacheFile = 16 << 20

// AppendCache encodes an immutable index after the caller's nonce prefix.
// Oversized files and unsupported entries stay on the normal repository path.
func (idx *Index) AppendCache(dst []byte, id restic.ID) []byte {
	idx.m.RLock()
	defer idx.m.RUnlock()
	if !idx.final || len(idx.ids) != 1 || idx.ids[0] != id || idx.byType[restic.InvalidBlob].len() != 0 {
		return nil
	}
	data, trees := idx.byType[restic.DataBlob].len(), idx.byType[restic.TreeBlob].len()
	// At most four five-byte integers per record, including the flag bit.
	if 12+32*uint64(len(idx.packs))+52*(uint64(data)+uint64(trees)) > MaxCacheFile {
		return nil
	}
	dst = slices.Grow(dst, 12+32*len(idx.packs)+52*int(data+trees)+16)
	order := binary.LittleEndian
	dst = order.AppendUint32(dst, uint32(len(idx.packs)))
	dst = order.AppendUint32(dst, uint32(data))
	dst = order.AppendUint32(dst, uint32(trees))
	for _, p := range idx.packs {
		dst = append(dst, p[:]...)
	}
	for _, typ := range [...]restic.BlobType{restic.DataBlob, restic.TreeBlob} {
		m := &idx.byType[typ]
		var pack uint32
		var next uint64
		for e := range m.values() {
			loc := e.location(m)
			dst = append(dst, e.id[:]...)
			// Most entries follow the previous blob in the same pack.
			n := uint64(loc.length) << 1
			if loc.packIndex != pack || uint64(loc.offset) != next {
				n |= 1
			}
			dst = binary.AppendUvarint(dst, n)
			dst = binary.AppendUvarint(dst, uint64(loc.uncompressedLength))
			if n&1 != 0 {
				dst = binary.AppendUvarint(dst, uint64(loc.packIndex))
				dst = binary.AppendUvarint(dst, uint64(loc.offset))
			}
			pack = loc.packIndex
			next = uint64(loc.offset) + uint64(loc.length)
		}
	}
	return dst
}

// DecodeCache accepts only already authenticated plaintext. Parse into an
// isolated index so even a malformed final record cannot affect the master.
func DecodeCache(b []byte, id restic.ID) *Index {
	if len(b) < 12 || len(b) > MaxCacheFile {
		return nil
	}
	order := binary.LittleEndian
	packs, data, trees := order.Uint32(b), order.Uint32(b[4:]), order.Uint32(b[8:])
	b = b[12:]
	if 32*uint64(packs)+34*(uint64(data)+uint64(trees)) > uint64(len(b)) {
		return nil
	}
	idx := NewIndex()
	idx.packs = make(restic.IDs, packs)
	for i := range idx.packs {
		idx.packs[i] = restic.ID(b[:32])
		b = b[32:]
	}
	for typ, count := range [restic.NumBlobTypes]uint32{restic.DataBlob: data, restic.TreeBlob: trees} {
		m := &idx.byType[typ]
		m.preallocate(int(count))
		var pack, off uint64
		for range count {
			if len(b) < 34 {
				return nil
			}
			blob := restic.ID(b[:32])
			b = b[32:]
			n, used := binary.Uvarint(b)
			if used <= 0 || n>>1 > math.MaxUint32 {
				return nil
			}
			b = b[used:]
			uncompressed, used := binary.Uvarint(b)
			if used <= 0 || uncompressed > math.MaxUint32 {
				return nil
			}
			b = b[used:]
			if n&1 != 0 {
				pack, used = binary.Uvarint(b)
				if used <= 0 {
					return nil
				}
				b = b[used:]
				off, used = binary.Uvarint(b)
				if used <= 0 {
					return nil
				}
				b = b[used:]
			}
			if pack >= uint64(packs) || off > math.MaxUint32 {
				return nil
			}
			m.add(blob, uint32(pack), uint32(off), uint32(n>>1), uint32(uncompressed))
			off += n >> 1
		}
	}
	if len(b) != 0 {
		return nil
	}
	idx.final = true
	idx.ids = restic.IDs{id}
	return idx
}
