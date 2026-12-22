package archiver

import (
	"bytes"
	"os"
	"slices"
	"sync"
	"testing"

	"github.com/restic/chunker"
	"github.com/restic/restic/internal/apfs"
	"github.com/restic/restic/internal/data"
	"github.com/restic/restic/internal/repository"
	"github.com/restic/restic/internal/restic"
)

func TestCloneCachePreservesExtentBoundaries(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "extent")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	em := &apfs.ExtentMap{DeviceID: 1}
	var payload []byte
	for i, n := range []int{32, chunker.MinSize, chunker.MinSize + 1} {
		em.Extents = append(em.Extents, apfs.Extent{
			LogicalOffset:  int64(len(payload)),
			Length:         int64(n),
			PhysicalOffset: int64(i+1) << 20,
		})
		payload = append(payload, bytes.Repeat([]byte{byte(i + 1)}, n)...)
	}
	em.LogicalSize = int64(len(payload))
	em.AllocatedBytes = em.LogicalSize
	if _, err = f.Write(payload); err != nil {
		t.Fatal(err)
	}

	factory := repository.TestRepository(t).ChunkerFactory()
	saver := &fileSaver{
		uploader:     &mockSaver{saved: make(map[string]int), buffers: restic.NewBlobBufferPool(chunker.MinSize + 1)},
		CompleteBlob: func(uint64) {},
	}
	save := func(cache *apfs.CloneExtentCache) []restic.ID {
		saver.APFSCloneCache = cache
		var node data.Node
		state := &fileChunkState{readBuf: make([]byte, chunkReadBufSize)}
		if !saver.saveAPFSExtents(t.Context(), factory.NewChunker(), state, f, em, &node, &futureNodeResult{}, &sync.Mutex{},
			func(err error) { t.Errorf("saving extents: %v", err) }, nil) {
			t.Fatal("save failed")
		}
		return node.Content
	}
	want := save(nil)
	if len(want) < 3 || want[0] != restic.Hash(payload[:32]) || want[1] != restic.Hash(payload[32:32+chunker.MinSize]) {
		t.Fatal("tiny extents must keep their own chunk boundaries")
	}
	cache := apfs.NewCloneExtentCache()
	cache.SnapshotDevice = 1
	if !slices.Equal(save(cache), want) || !slices.Equal(save(cache), want) || cache.Hits != 1 || cache.Saved != chunker.MinSize+1 {
		t.Fatalf("expected identical content and only a single large hit, got %d hits and %d bytes", cache.Hits, cache.Saved)
	}

	// A physical alias is insufficient. Re-read the changed logical bytes.
	if _, err = f.WriteAt([]byte{0}, em.LogicalSize-1); err != nil {
		t.Fatal(err)
	}
	updated := save(cache)
	if slices.Equal(updated, want) || !slices.Equal(updated, save(nil)) || cache.Hits != 1 {
		t.Fatal("reused a stale clone extent")
	}
}
