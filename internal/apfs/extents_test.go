package apfs

import (
	"testing"

	"github.com/restic/restic/internal/restic"
)

func TestCloneExtentCacheAccounting(t *testing.T) {
	cache := NewCloneExtentCache()
	b1 := restic.Hash([]byte("clone-block-1"))
	b2 := restic.Hash([]byte("clone-block-2"))

	// Miss before recording.
	if _, ok := cache.Lookup(1, 4096, 1024*1024); ok {
		t.Fatal("expected cache miss on empty CloneExtentCache")
	}

	cache.Record(1, 4096, 1024*1024, []restic.ID{b1, b2})

	// On darwin, Lookup hits and accounts for saved bytes; on !darwin stub, returns false.
	got, ok := cache.Lookup(1, 4096, 1024*1024)
	if ok {
		if len(got.BlobIDs) != 2 || !got.BlobIDs[0].Equal(b1) || !got.BlobIDs[1].Equal(b2) {
			t.Fatalf("unexpected cached blobs: %+v", got)
		}
		if cache.Hits != 1 || cache.Saved != 1024*1024 {
			t.Fatalf("unexpected hit/saved stats: hits=%d saved=%d", cache.Hits, cache.Saved)
		}
	}
}
