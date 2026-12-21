package index

import (
	"math"
	"math/rand"
	"testing"
	"time"

	"github.com/restic/restic/internal/restic"
	rtest "github.com/restic/restic/internal/test"
)

func TestIndexMapBasic(t *testing.T) {
	t.Parallel()

	var (
		id restic.ID
		m  indexMap
		r  = rand.New(rand.NewSource(98765))
	)

	for i := 1; i <= 400; i++ {
		r.Read(id[:])
		rtest.Assert(t, m.get(id) == nil, "%v retrieved but not added", id)

		m.add(id, 0, 0, 0, 0)
		rtest.Assert(t, m.get(id) != nil, "%v added but not retrieved", id)
		rtest.Equals(t, uint(i), m.len())
	}
}

func TestIndexMapForeach(t *testing.T) {
	t.Parallel()

	const N = 10

	var m indexMap

	// Don't crash on empty map.
	for range m.values() {
		// empty iteration
	}

	for i := range N {
		var id restic.ID
		id[0] = byte(i)
		m.add(id, uint32(i), uint32(i), uint32(i), uint32(i/2))
	}

	seen := make(map[int]struct{})
	for e := range m.values() {
		i := int(e.id[0])
		loc := e.location(&m)
		rtest.Assert(t, i < N, "unknown id %v in indexMap", e.id)
		rtest.Equals(t, uint32(i), loc.packIndex)
		rtest.Equals(t, i, int(loc.length))
		rtest.Equals(t, i, int(loc.offset))
		rtest.Equals(t, i/2, int(loc.uncompressedLength))

		seen[i] = struct{}{}
	}

	rtest.Equals(t, N, len(seen))

	ncalls := 0
	for range m.values() {
		ncalls++
		break
	}
	rtest.Equals(t, 1, ncalls)
}

func TestIndexMapForeachWithID(t *testing.T) {
	t.Parallel()

	const ndups = 3

	var (
		id restic.ID
		m  indexMap
		r  = rand.New(rand.NewSource(1234321))
	)
	r.Read(id[:])

	// No result (and no crash) for empty map.
	n := 0
	for range m.valuesWithID(id) {
		n++
	}
	rtest.Equals(t, 0, n)

	// Test insertion and retrieval of duplicates.
	for i := range ndups {
		m.add(id, uint32(i), 0, 0, 0)
	}

	for range 100 {
		var otherid restic.ID
		r.Read(otherid[:])
		m.add(otherid, math.MaxUint32, 0, 0, 0)
	}

	n = 0
	var packs [ndups]bool
	for e := range m.valuesWithID(id) {
		packs[e.location(&m).packIndex] = true
		n++
	}
	rtest.Equals(t, ndups, n)

	for i := range packs {
		rtest.Assert(t, packs[i], "duplicate from pack %d not retrieved", i)
	}
}

func TestHashedArrayTree(t *testing.T) {
	hat := newHAT()
	const testSize = 1024
	for i := range uint(testSize) {
		rtest.Assert(t, hat.Size() == i, "expected hat size %v got %v", i, hat.Size())
		e, idx := hat.Alloc()
		rtest.Assert(t, idx == i, "expected entry at idx %v got %v", i, idx)
		e.sizes = uint64(i)
	}
	for i := range uint(testSize) {
		e := hat.Ref(i)
		rtest.Assert(t, e.sizes == uint64(i), "expected entry to contain %v got %v", uint32(i), e.sizes)
	}
}

func BenchmarkIndexMapHash(b *testing.B) {
	var m indexMap
	m.add(restic.ID{}, 0, 0, 0, 0) // Trigger lazy initialization.

	ids := make([]restic.ID, 128) // 4 KiB.
	r := rand.New(rand.NewSource(time.Now().UnixNano()))
	for i := range ids {
		r.Read(ids[i][:])
	}

	b.ReportAllocs()
	b.SetBytes(int64(len(restic.ID{}) * len(ids)))
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		for _, id := range ids {
			m.hash(id)
		}
	}
}

func TestIndexMapFirstIndex(t *testing.T) {
	t.Parallel()

	var (
		id restic.ID
		m  indexMap
		r  = rand.New(rand.NewSource(98765))
		fi = make(map[restic.ID]int)
	)

	for i := 1; i <= 400; i++ {
		r.Read(id[:])
		rtest.Equals(t, -1, m.firstIndex(id), "wrong firstIndex for nonexistent id")

		m.add(id, 0, 0, 0, 0)
		idx := m.firstIndex(id)
		rtest.Equals(t, i, idx, "unexpected index for id")
		fi[id] = idx
	}
	// iterate over blobs, as this is a hashmap the order is effectively random
	for id, idx := range fi {
		rtest.Equals(t, idx, m.firstIndex(id), "wrong index returned")
	}
}

func TestIndexMapFirstIndexDuplicates(t *testing.T) {
	t.Parallel()

	var (
		id restic.ID
		m  indexMap
		r  = rand.New(rand.NewSource(98765))
	)

	r.Read(id[:])
	for i := 1; i <= 10; i++ {
		m.add(id, 0, 0, 0, 0)
	}
	idx := m.firstIndex(id)
	rtest.Equals(t, 1, idx, "unexpected index for id")
}

func TestCompactLocationsAndChainLinks(t *testing.T) {
	var m indexMap
	locations := []entryLocation{
		{}, {widePack - 1, offsetMask, lengthMask, lengthMask},
		{123, 0x3aa5522, 0x123456, 0x7edcba},
		{widePack, 0, 0, 0}, {0, offsetMask + 1, 0, 0},
		{0, 0, lengthMask + 1, 0}, {0, 0, 0, lengthMask + 1},
		{math.MaxUint32, math.MaxUint32, math.MaxUint32, math.MaxUint32},
	}
	for _, loc := range locations {
		var e indexEntry
		e.setLocation(&m, loc)
		for _, head := range []uint{^uint(0), 0, 1, 17} {
			e.setNext(head)
			rtest.Equals(t, bloomCleanID(head), e.next())
			rtest.Equals(t, loc, e.location(&m))
			length, uncompressed := e.lengths(&m)
			rtest.Equals(t, loc.length, length)
			rtest.Equals(t, loc.uncompressedLength, uncompressed)
		}
	}
	rtest.Equals(t, len(locations)-3, len(m.wide))

	// Keep the same ID in distinct packs, including wide locations, across
	// rehashes. A second ID with the same bucket and Bloom bit must miss.
	var id, other restic.ID
	m = indexMap{}
	for _, loc := range locations {
		m.add(id, loc.packIndex, loc.offset, loc.length, loc.uncompressedLength)
	}
	m.preallocate(4096)
	for i := 1; ; i++ {
		other[28], other[29], other[30], other[31] = byte(i>>24), byte(i>>16), byte(i>>8), byte(i)
		if m.hash(id) == m.hash(other) {
			break
		}
	}
	rtest.Assert(t, m.get(other) == nil && m.firstIndex(other) == -1, "false positive")
	m.add(other, 33, 0, 0, 0)
	for i := range 2 {
		if i == 1 {
			m.preallocate(100000)
		}
		n := len(locations)
		for e := range m.valuesWithID(id) {
			n--
			rtest.Equals(t, locations[n], e.location(&m))
		}
		rtest.Equals(t, 0, n)
		rtest.Equals(t, 1, m.firstIndex(id))
		rtest.Equals(t, len(locations)+1, m.firstIndex(other))
	}
}

func TestIndexBlockGrowthDoesNotCopyLargeBlocks(t *testing.T) {
	h := newHAT()
	h.preallocate(1 << 20)
	e, _ := h.Alloc()
	h.preallocate(1 << 24)
	if h.Ref(0) != e || h.blockSize != 4096 {
		t.Fatal("large index growth copied existing blocks")
	}
}

func TestMergeEntryDropsOnlyIdenticalLocations(t *testing.T) {
	var m indexMap
	id := restic.NewRandomID()
	p := restic.NewRandomID()
	packs := restic.IDs{p, p, restic.NewRandomID()}
	for _, loc := range []entryLocation{
		{0, 0, 512, 0}, {1, 0, 512, 0}, // duplicate pack ID and location
		{2, 0, 512, 0}, {1, 1, 512, 0}, {1, 0, 513, 0}, {1, 0, 512, 1024},
		{0, 1 << 27, 512, 0}, {1, 1 << 27, 512, 0}, // same wide location
	} {
		m.mergeEntry(id, loc, packs)
	}
	rtest.Equals(t, uint(6), m.len())
	rtest.Equals(t, 1, len(m.wide))
}

func TestIndexBlockTransition(t *testing.T) {
	h := newHAT()
	for i := range uint(70000) {
		e, n := h.Alloc()
		if n != i {
			t.Fatal(n)
		}
		e.sizes = uint64(i + 1)
	}
	for i := range h.Size() {
		if h.Ref(i).sizes != uint64(i+1) {
			t.Fatalf("lost entry %d", i)
		}
	}
}
