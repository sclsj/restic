package apfs

import (
	"bytes"
	"testing"

	"github.com/restic/chunker"
	"github.com/restic/restic/internal/restic"
)

func TestCloneExtentCacheAdmission(t *testing.T) {
	cache := NewCloneExtentCache()
	cache.SnapshotDevice = 1
	ext := Extent{Length: chunker.MinSize + 1, PhysicalOffset: 4096}
	if !cache.ShouldTrack(1, ext) {
		t.Fatal("lost a potentially multi-chunk extent")
	}
	if (*CloneExtentCache)(nil).ShouldTrack(1, ext) || cache.ShouldTrack(2, ext) ||
		cache.ShouldTrack(0, ext) || NewCloneExtentCache().ShouldTrack(1, ext) {
		t.Fatal("accepted a nil, unbound or mismatched device")
	}
	for _, ineligible := range []Extent{
		{Length: 32, PhysicalOffset: 4096},
		{Length: chunker.MinSize, PhysicalOffset: 4096},
		{Length: ext.Length},
		{Length: ext.Length, PhysicalOffset: 4096, IsHole: true},
	} {
		if cache.ShouldTrack(1, ineligible) {
			t.Errorf("accepted %+v", ineligible)
		}
	}
}

func TestCloneExtentCacheFIFO(t *testing.T) {
	cache := NewCloneExtentCache()
	cache.SnapshotDevice = 1
	payload := []byte("stored content")
	size := int64(len(payload))
	id := restic.Hash(payload)
	ids := []restic.ID{id}
	// Wrap twice and refresh a duplicate on each pass. Neither replacement
	// nor a verified hit may duplicate a slot in the ring.
	for i := int64(1); i <= 2*maxCloneEntries+7; i++ {
		cache.RecordVerified(1, i, size, ids, id)
		cache.RecordVerified(1, i, size, ids, id)
	}
	ids[0] = restic.ID{}
	if len(cache.entries) != maxCloneEntries || cache.blobIDs != maxCloneEntries {
		t.Fatalf("retained %d keys and %d IDs", len(cache.entries), cache.blobIDs)
	}
	for _, off := range []int64{1, maxCloneEntries + 7, maxCloneEntries + 8, 2*maxCloneEntries + 7} {
		got, hit := cache.LookupVerified(t.Context(), 1, off, size, bytes.NewReader(payload))
		want := off > maxCloneEntries+7
		if hit != want || hit && (len(got.BlobIDs) != 1 || got.BlobIDs[0] != id) {
			t.Errorf("offset %d got hit=%v, value=%v, want hit=%v", off, hit, got, want)
		}
	}
}

func TestCloneExtentCacheBlobBudget(t *testing.T) {
	cache := NewCloneExtentCache()
	cache.SnapshotDevice = 1
	id := restic.Hash([]byte("test"))
	ids := make([]restic.ID, maxCloneBlobIDs+1)
	for i := range ids {
		ids[i] = id
	}
	record := func(offset int64, n int) {
		cache.RecordVerified(1, offset, 4096, ids[:n], id)
	}
	record(1, len(ids))
	if len(cache.entries) != 0 {
		t.Fatal("a single oversized record bypassed the budget")
	}
	record(1, 1)
	record(1, 4)
	record(2, maxCloneBlobIDs-4)
	record(1, 5) // no room to grow this record
	if cache.blobIDs != maxCloneBlobIDs || len(cache.entries) != 2 {
		t.Fatal("incorrect budget after replacing a key")
	}
	record(3, maxCloneBlobIDs) // must evict both previous records
	if cache.blobIDs != maxCloneBlobIDs || len(cache.entries) != 1 {
		t.Fatal("failed to evict enough records")
	}
	record(3, 1)
	record(4, 1)
	if cache.blobIDs != 2 || len(cache.entries) != 2 {
		t.Fatal("shrinking a record did not return space")
	}
}

// Reading the source must not hold the cache lock. Simulate a replacement
// after lookup but before verification completes.
type replacingReader struct {
	*bytes.Reader
	replace func()
}

func (r replacingReader) Read(p []byte) (int, error) {
	r.replace()
	return r.Reader.Read(p)
}

func TestCloneExtentCacheReplacedDuringVerification(t *testing.T) {
	cache := NewCloneExtentCache()
	cache.SnapshotDevice = 1
	a, b := []byte("A"), []byte("B")
	oldID, newID := restic.Hash(a), restic.Hash(b)
	cache.RecordVerified(1, 1, 1, []restic.ID{oldID}, oldID)
	got, ok := cache.LookupVerified(t.Context(), 1, 1, 1, replacingReader{bytes.NewReader(a), func() {
		cache.RecordVerified(1, 1, 1, []restic.ID{newID}, newID)
	}})
	if !ok || got.BlobIDs[0] != oldID {
		t.Fatal("in-flight verifier observed replacement IDs")
	}
	if _, ok := cache.LookupVerified(t.Context(), 1, 1, 1, bytes.NewReader(a)); ok {
		t.Fatal("accepted obsolete bytes after replacement")
	}
}
