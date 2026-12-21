package index

import (
	"hash/maphash"
	"iter"
	"math"

	"github.com/restic/restic/internal/repository/crypto"
	"github.com/restic/restic/internal/restic"
)

// An indexMap is a chained hash table that maps blob IDs to indexEntries.
// It allows storing multiple entries with the same key.
//
// IndexMap uses some optimizations that are not compatible with supporting
// deletions.
//
// The buckets in this hash table contain only pointers, rather than inlined
// key-value pairs like the standard Go map. This way, only a pointer array
// needs to be resized when the table grows, preventing memory usage spikes.
//
// On 64-bit systems each bucket head carries a 28-bit Bloom filter for
// the whole chain. The remaining 36 bits identify an entry. Only the
// entry number is needed inside the chain. Always compare full IDs.
type indexMap struct {
	// The number of buckets is always a power of two and never zero.
	buckets    []uint
	numentries uint

	seed maphash.Seed

	blockList        hashedArrayTree
	wide             []entryLocation
	conflictingSizes bool
}

const (
	maxLoad = 4 // Max. number of entries per bucket.
)

// add inserts an indexEntry for the given arguments into the map,
// using id as the key.
func (m *indexMap) add(id restic.ID, packIdx uint32, offset, length uint32, uncompressedLength uint32) {
	m.preallocate(int(m.numentries) + 1)
	m.insert(m.hash(id), id, entryLocation{packIdx, offset, length, uncompressedLength})
}

// mergeEntry hashes each ID once. Different pack numbers can refer to the
// same pack, so compare actual pack IDs before dropping an exact duplicate.
func (m *indexMap) mergeEntry(id restic.ID, loc entryLocation, packs restic.IDs) {
	m.preallocate(int(m.numentries) + 1)
	h := m.hash(id)
	head := m.buckets[h]
	if bloomHasID(head, id) {
		for n := head; n != 0; {
			e := m.resolve(n)
			if e.id == id {
				old := e.location(m)
				// Parallel decoding can change which duplicate is returned
				// first. Never reuse a validation across ambiguous lengths.
				if old.plaintextSize() != loc.plaintextSize() {
					m.conflictingSizes = true
				}
				if old.offset == loc.offset && old.length == loc.length &&
					old.uncompressedLength == loc.uncompressedLength && packs[old.packIndex] == packs[loc.packIndex] {
					return
				}
			}
			n = e.next()
		}
	}
	m.insert(h, id, loc)
}

func (m *indexMap) insert(h uint, id restic.ID, loc entryLocation) {
	e, idx := m.newEntry()
	e.id = id
	e.setLocation(m, loc)
	e.setNext(m.buckets[h])
	m.buckets[h] = bloomInsertID(idx, m.buckets[h], id)
	m.numentries++
}

// values returns an iterator over all entries in the map.
func (m *indexMap) values() iter.Seq[*indexEntry] {
	return func(yield func(*indexEntry) bool) {
		blockCount := m.blockList.Size()
		for i := uint(1); i < blockCount; i++ {
			if !yield(m.resolve(i)) {
				return
			}
		}
	}
}

// valuesWithID returns an iterator over all entries with the given id.
func (m *indexMap) valuesWithID(id restic.ID) iter.Seq[*indexEntry] {
	return func(yield func(*indexEntry) bool) {
		if len(m.buckets) == 0 {
			return
		}

		h := m.hash(id)
		ei := m.buckets[h]
		if !bloomHasID(ei, id) {
			return
		}
		for ei != 0 {
			e := m.resolve(ei)
			ei = e.next()
			if e.id != id {
				continue
			}
			if !yield(e) {
				return
			}
		}
	}
}

// get returns the first entry for the given id.
func (m *indexMap) get(id restic.ID) *indexEntry {
	if len(m.buckets) == 0 {
		return nil
	}

	h := m.hash(id)
	ei := m.buckets[h]
	if !bloomHasID(ei, id) {
		return nil
	}
	for ei != 0 {
		e := m.resolve(ei)
		if e.id == id {
			return e
		}
		ei = e.next()
	}
	return nil
}

// firstIndex returns the index of the first entry for ID id.
// This index is guaranteed to never change.
func (m *indexMap) firstIndex(id restic.ID) int {
	if len(m.buckets) == 0 {
		return -1
	}

	idx := -1
	h := m.hash(id)
	ei := m.buckets[h]
	if !bloomHasID(ei, id) {
		return -1
	}
	for ei != 0 {
		e := m.resolve(ei)
		cur := bloomCleanID(ei)
		ei = e.next()
		if e.id != id {
			continue
		}
		if int(cur) < idx || idx == -1 {
			// casting from uint to int is unproblematic as we'd run out of memory
			// before this can result in an overflow.
			idx = int(cur)
		}
	}
	return idx
}

func (m *indexMap) preallocate(numEntries int) {
	if numEntries == 0 {
		return
	}
	if len(m.buckets) == 0 {
		m.init() // Perform lazy initialization.
	}

	// new size must be a power of two
	newSize := len(m.buckets)
	for newSize < (numEntries+maxLoad-1)/maxLoad {
		newSize *= 2
	}
	if newSize == len(m.buckets) {
		return
	}

	m.buckets = make([]uint, newSize)

	blockCount := m.blockList.Size()
	for i := uint(1); i < blockCount; i++ {
		e := m.resolve(i)

		h := m.hash(e.id)
		e.setNext(m.buckets[h])
		m.buckets[h] = bloomInsertID(i, m.buckets[h], e.id)
	}

	m.blockList.preallocate(uint(numEntries) + 1)
}

func (m *indexMap) hash(id restic.ID) uint {
	// We use maphash to prevent backups of specially crafted inputs
	// from degrading performance.
	// While SHA-256 should be collision-resistant, for hash table indices
	// we use only a few bits of it and finding collisions for those is
	// much easier than breaking the whole algorithm.
	h := uint(maphash.Bytes(m.seed, id[:]))
	return h & uint(len(m.buckets)-1)
}

func (m *indexMap) init() {
	const initialBuckets = 64
	m.seed = maphash.MakeSeed()
	m.buckets = make([]uint, initialBuckets)
	// first entry in blockList serves as null byte
	m.blockList = *newHAT()
	m.newEntry()
}

func (m *indexMap) len() uint { return m.numentries }

func (m *indexMap) newEntry() (*indexEntry, uint) {
	entry, idx := m.blockList.Alloc()
	if idx != bloomCleanID(idx) {
		panic("repository index size overflow")
	}
	return entry, idx
}

func (m *indexMap) resolve(idx uint) *indexEntry {
	return m.blockList.Ref(bloomCleanID(idx))
}

// On 32-bit systems, the bloom filter compiles away into a no-op.
const bloomShift = 36
const bloomMask = 1<<bloomShift - 1

func bloomCleanID(idx uint) uint {
	// extra variable to compile on 32bit systems
	bloomMask := uint64(bloomMask)
	return idx & uint(bloomMask)
}

func bloomForID(id restic.ID) uint {
	// A bloom filter with a single hash function seems to work best.
	// This is probably because the entry chains can be quite long, such that several entries end
	// up in the same bloom filter. In this case, a single hash function yields the lowest false positive rate.
	k1 := id[0] % (64 - bloomShift)
	return uint(1 << k1)
}

// bloomHasID returns whether the idx could contain the id. Returns false only if the index cannot contain the id.
// It may return true even if the id is not present in the entry chain. However, those false positives are expected to be rare.
func bloomHasID(idx uint, id restic.ID) bool {
	if math.MaxUint == math.MaxUint32 {
		// On 32-bit systems, the bloom filter is empty for all entries.
		// Thus, simply check if there is a next entry.
		return idx != 0
	}
	bloom := idx >> bloomShift
	return bloom&bloomForID(id) != 0
}

func bloomInsertID(idx uint, nextIdx uint, id restic.ID) uint {
	// extra variable to compile on 32bit systems
	bloomMask := uint64(bloomMask)
	oldBloom := (nextIdx & ^uint(bloomMask))
	newBloom := bloomForID(id) << bloomShift
	return idx | oldBloom | newBloom
}

// Keep the full ID inline. The other two words normally hold a 36-bit
// chain link, a 19-bit pack number, a 27-bit offset and two 23-bit lengths.
// Ordinary chunks in packs up to 128 MiB need no side lookup.
// The reserved pack number makes the second word an index into wide,
// preserving all four uint32 fields even for unusual or very large packs.
// These words are internal to the map and never written to the repository.
type indexEntry struct {
	id    restic.ID
	link  uint64 // low 36 bits next, then pack number, then high 9 bits of offset
	sizes uint64 // length, uncompressed length, low 18 bits of offset
}

type entryLocation struct {
	packIndex, offset, length, uncompressedLength uint32
}

func (loc entryLocation) plaintextSize() uint {
	if loc.uncompressedLength != 0 {
		return uint(loc.uncompressedLength)
	}
	return uint(crypto.PlaintextLength(int(loc.length)))
}

const (
	packBits        = 19
	lengthBits      = 23
	offsetLowBits   = 64 - 2*lengthBits
	offsetHighShift = bloomShift + packBits
	widePack        = 1<<packBits - 1
	lengthMask      = 1<<lengthBits - 1
	offsetMask      = 1<<(offsetLowBits+64-offsetHighShift) - 1
)

func (e *indexEntry) setNext(head uint) {
	e.link = e.link&^bloomMask | uint64(head)&bloomMask
}

func (e *indexEntry) next() uint { return uint(e.link & bloomMask) }

func (e *indexEntry) setLocation(m *indexMap, loc entryLocation) {
	if loc.packIndex >= widePack || loc.offset > offsetMask || loc.length|loc.uncompressedLength > lengthMask {
		e.link = widePack << bloomShift
		e.sizes = uint64(len(m.wide))
		m.wide = append(m.wide, loc)
		return
	}
	e.link = uint64(loc.packIndex)<<bloomShift | uint64(loc.offset>>offsetLowBits)<<offsetHighShift
	e.sizes = uint64(loc.length) | uint64(loc.uncompressedLength)<<lengthBits | uint64(loc.offset)<<(2*lengthBits)
}

// Checkpoint validation needs only lengths, so leave the split offset
// and pack location untouched on this hot path.
func (e *indexEntry) lengths(m *indexMap) (uint32, uint32) {
	if uint32(e.link>>bloomShift)&widePack == widePack {
		loc := m.wide[e.sizes]
		return loc.length, loc.uncompressedLength
	}
	return e.inlineLengths()
}

func (e *indexEntry) inlineLengths() (uint32, uint32) {
	return uint32(e.sizes) & lengthMask, uint32(e.sizes>>lengthBits) & lengthMask
}

func (e *indexEntry) location(m *indexMap) entryLocation {
	packIndex := uint32(e.link>>bloomShift) & widePack
	if packIndex == widePack {
		return m.wide[e.sizes]
	}
	length, uncompressed := e.inlineLengths()
	return entryLocation{
		packIndex:          packIndex,
		offset:             uint32(e.link>>offsetHighShift)<<offsetLowBits | uint32(e.sizes>>(2*lengthBits)),
		length:             length,
		uncompressedLength: uncompressed,
	}
}

type hashedArrayTree struct {
	mask      uint
	maskShift uint
	blockSize uint

	size      uint
	blockList [][]indexEntry
}

func newHAT() *hashedArrayTree {
	// start with a small block size
	blockSizePower := uint(2)
	blockSize := uint(1 << blockSizePower)

	return &hashedArrayTree{
		mask:      blockSize - 1,
		maskShift: blockSizePower,
		blockSize: blockSize,
		size:      0,
		blockList: make([][]indexEntry, blockSize),
	}
}

func (h *hashedArrayTree) Alloc() (*indexEntry, uint) {
	h.grow()
	size := h.size
	idx, subIdx := h.index(size)
	h.size++
	return &h.blockList[idx][subIdx], size
}

func (h *hashedArrayTree) index(pos uint) (idx uint, subIdx uint) {
	subIdx = pos & h.mask
	idx = pos >> h.maskShift
	return
}

func (h *hashedArrayTree) Ref(pos uint) *indexEntry {
	if pos >= h.size {
		panic("array index out of bounds")
	}

	idx, subIdx := h.index(pos)
	return &h.blockList[idx][subIdx]
}

func (h *hashedArrayTree) Size() uint {
	return h.size
}

func (h *hashedArrayTree) preallocate(numEntries uint) {
	if numEntries == 0 || (numEntries-1)>>h.maskShift < uint(len(h.blockList)) {
		return
	}

	// Keep the directory of block pointers small enough for random lookups.
	// Switch to 192 KiB blocks just once after 65,536 entries. From there
	// on, growth copies only pointers, regardless of the repository size.
	old := h.blockList
	oldSize := h.blockSize
	for h.blockSize < 256 && h.blockSize*h.blockSize < numEntries {
		h.blockSize *= 2
		h.maskShift++
	}
	if h.blockSize == 256 && numEntries > 256*256 {
		h.blockSize = 4096
		h.maskShift = 12
	}
	h.mask = h.blockSize - 1
	last, _ := h.index(numEntries - 1)
	if oldSize == h.blockSize {
		h.blockList = make([][]indexEntry, max(2*len(old), int(last)+1))
		copy(h.blockList, old)
		return
	}
	h.blockList = make([][]indexEntry, max(min(h.blockSize, 256), last+1))
	for i, src := range old {
		if src == nil {
			break
		}
		idx, sub := h.index(uint(i) * oldSize)
		if sub == 0 {
			h.blockList[idx] = make([]indexEntry, h.blockSize)
		}
		copy(h.blockList[idx][sub:], src)
	}
}

func (h *hashedArrayTree) grow() {
	h.preallocate(h.size + 1)

	idx, subIdx := h.index(h.size)
	if subIdx == 0 {
		// new index entry batch
		h.blockList[idx] = make([]indexEntry, h.blockSize)
	}
}
