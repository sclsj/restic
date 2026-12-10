package apfs

import (
	"encoding/json"
	"sync"
	"testing"

	"github.com/restic/restic/internal/restic"
)

func TestCloneExtentCacheAccountingAndConcurrency(t *testing.T) {
	cache := NewCloneExtentCache()
	b1 := restic.Hash([]byte("clone-block-1"))
	b2 := restic.Hash([]byte("clone-block-2"))

	// Miss before recording, and invalid zero/negative offsets always miss.
	if _, ok := cache.Lookup(1, 4096, 1024*1024); ok {
		t.Fatal("expected cache miss on empty CloneExtentCache")
	}
	cache.Record(1, 0, 4096, []restic.ID{b1})
	if _, ok := cache.Lookup(1, 0, 4096); ok {
		t.Fatal("expected physOff==0 to never be cached")
	}

	cache.Record(1, 4096, 1024*1024, []restic.ID{b1, b2})

	got, ok := cache.Lookup(1, 4096, 1024*1024)
	if !ok {
		t.Fatal("expected cache hit after Record")
	}
	if len(got.BlobIDs) != 2 || !got.BlobIDs[0].Equal(b1) || !got.BlobIDs[1].Equal(b2) {
		t.Fatalf("unexpected cached blobs: %+v", got)
	}
	if cache.Hits != 1 || cache.Saved != 1024*1024 {
		t.Fatalf("unexpected hit/saved stats: hits=%d saved=%d", cache.Hits, cache.Saved)
	}

	// Different device or length must miss.
	if _, ok := cache.Lookup(2, 4096, 1024*1024); ok {
		t.Fatal("expected cache miss for different device ID")
	}
	if _, ok := cache.Lookup(1, 4096, 512*1024); ok {
		t.Fatal("expected cache miss for different extent length")
	}

	// Concurrent reads/writes must be race-free.
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				off := int64((idx*100 + i + 1) * 4096)
				cache.Record(1, off, 4096, []restic.ID{b1})
				_, _ = cache.Lookup(1, off, 4096)
			}
		}(g)
	}
	wg.Wait()
}

func TestSparseOffsetMappingAndParsing(t *testing.T) {
	extents := []Extent{
		{LogicalOffset: 0, Length: 1024, IsHole: true},             // leading hole
		{LogicalOffset: 1024, Length: 2048, PhysicalOffset: 4096},  // data [0..2048) -> logical [1024..3072)
		{LogicalOffset: 3072, Length: 4096, IsHole: true},          // middle hole
		{LogicalOffset: 7168, Length: 1024, PhysicalOffset: 12288}, // data [2048..3072) -> logical [7168..8192)
		{LogicalOffset: 8192, Length: 8192, IsHole: true},          // trailing hole
	}

	if !HasSparseHoles(extents) {
		t.Fatal("expected HasSparseHoles=true")
	}
	if HasSparseHoles([]Extent{{LogicalOffset: 0, Length: 4096}}) {
		t.Fatal("expected HasSparseHoles=false for dense extent list")
	}

	cases := []struct {
		dataOff int64
		want    int64
	}{
		{0, 1024},
		{512, 1536},
		{2047, 3071},
		{2048, 7168},
		{3071, 8191},
	}
	for _, tc := range cases {
		got, err := MapDataOffsetToLogical(extents, tc.dataOff)
		if err != nil {
			t.Fatalf("MapDataOffsetToLogical(%d) unexpected err: %v", tc.dataOff, err)
		}
		if got != tc.want {
			t.Fatalf("MapDataOffsetToLogical(%d) = %d, want %d", tc.dataOff, got, tc.want)
		}
	}

	if _, err := MapDataOffsetToLogical(extents, -1); err == nil {
		t.Fatal("expected error for negative dataOffset")
	}
	if _, err := MapDataOffsetToLogical(extents, 3072); err == nil {
		t.Fatal("expected error for out-of-range dataOffset")
	}

	raw, err := json.Marshal(extents)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	decoded, err := ParseSparseExtents(raw)
	if err != nil || len(decoded) != len(extents) {
		t.Fatalf("ParseSparseExtents failed: len=%d err=%v", len(decoded), err)
	}
	if _, err := ParseSparseExtents(json.RawMessage(`{invalid`)); err == nil {
		t.Fatal("expected error decoding malformed sparse_extents JSON")
	}
}
