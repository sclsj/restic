//go:build darwin || linux

package apfs

import (
	"bytes"
	"encoding/binary"
	"os"
	"runtime"
	"syscall"
	"testing"
	"time"

	"github.com/restic/chunker"
	"github.com/restic/restic/internal/restic"
)

// Reproduce the old unbounded map only in the opt-in benchmark. Use the
// production lookup and SHA-256 verification path for all three policies.
func recordUnbounded(c *CloneExtentCache, ext Extent, blobs []restic.ID, digest restic.ID) {
	if c.SnapshotDevice != 1 || ext.PhysicalOffset <= 0 || ext.Length <= 0 || len(blobs) == 0 || digest.IsNull() {
		return
	}
	for _, id := range blobs {
		if id.IsNull() {
			return
		}
	}
	key := PhysicalExtentKey{DeviceID: 1, PhysicalOffset: ext.PhysicalOffset, Length: ext.Length}
	c.mu.Lock()
	c.entries[key] = CachedExtentBlobs{BlobIDs: append([]restic.ID(nil), blobs...), Bytes: uint64(ext.Length), Digest: digest}
	c.mu.Unlock()
}

func cloneScaleCPU(t *testing.T) time.Duration {
	var usage syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &usage); err != nil {
		t.Fatal(err)
	}
	return time.Duration(usage.Utime.Nano() + usage.Stime.Nano())
}

// TestCloneExtentCacheScale isolates hint admission, storage and reuse.
// It excludes ordinary file I/O, chunking and uploading. In particular, a
// faster lookup because of a miss is not an end-to-end improvement.
func TestCloneExtentCacheScale(t *testing.T) {
	if os.Getenv("RESTIC_TEST_CLONE_SCALE") != "1" {
		t.Skip("set RESTIC_TEST_CLONE_SCALE=1 to exercise a million hints")
	}
	for _, policy := range []string{"unbounded", "fifo", "fifo-gated"} {
		t.Run(policy, func(t *testing.T) {
			const tinyCount = 1_000_000
			const probes = 128
			large := bytes.Repeat([]byte{0x9b}, chunker.MinSize+1)
			digest := restic.Hash(large)
			ids := []restic.ID{restic.Hash(large[:chunker.MinSize]), restic.Hash(large[chunker.MinSize:])}
			reader := bytes.NewReader(large)
			ctx := t.Context()
			runtime.GC()
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			cache := NewCloneExtentCache()
			cache.SnapshotDevice = 1
			if policy == "unbounded" {
				cache.entries = make(map[PhysicalExtentKey]CachedExtentBlobs, 16384)
			}
			record := func(ext Extent, blobs []restic.ID, digest restic.ID) {
				if policy == "unbounded" {
					recordUnbounded(cache, ext, blobs, digest)
				} else {
					cache.RecordVerified(1, ext.PhysicalOffset, ext.Length, blobs, digest)
				}
			}
			seed := func(first, count int) {
				for i := first; i < first+count; i++ {
					record(Extent{PhysicalOffset: int64(i) << 20, Length: int64(len(large))}, ids, digest)
				}
			}
			probe := func(first int) int {
				hits := 0
				for i := first; i < first+probes; i++ {
					reader.Reset(large)
					got, ok := cache.LookupVerified(ctx, 1, int64(i)<<20, int64(len(large)), reader)
					if ok {
						if len(got.BlobIDs) != len(ids) || got.BlobIDs[0] != ids[0] || got.BlobIDs[1] != ids[1] {
							t.Fatal("incorrect verified IDs")
						}
						hits++
					}
				}
				return hits
			}

			seed(1, probes)
			startCPU := cloneScaleCPU(t)
			start := time.Now()
			var tiny [32]byte
			for i := 1; i <= tinyCount; i++ {
				ext := Extent{PhysicalOffset: int64(i) << 12, Length: int64(len(tiny))}
				if policy == "fifo-gated" && !cache.ShouldTrack(1, ext) {
					continue
				}
				if _, ok := cache.LookupVerified(ctx, 1, ext.PhysicalOffset, ext.Length, reader); ok {
					t.Fatal("unexpected tiny alias")
				}
				binary.LittleEndian.PutUint64(tiny[:], uint64(i))
				id := restic.Hash(tiny[:])
				record(ext, []restic.ID{id}, id)
			}
			elapsed := time.Since(start)
			cpu := cloneScaleCPU(t) - startCPU
			runtime.GC()
			runtime.ReadMemStats(&after)
			retained := int64(after.HeapAlloc) - int64(before.HeapAlloc)
			entries := len(cache.entries)
			expected := map[string]int{"unbounded": tinyCount + probes, "fifo": maxCloneEntries, "fifo-gated": probes}
			if entries != expected[policy] {
				t.Fatalf("%d entries after tiny hints, want %d", entries, expected[policy])
			}
			postTiny := probe(1)
			seed(probes+1, maxCloneEntries)
			distant, recent := probe(1), probe(maxCloneEntries+1)
			if recent != probes || (policy == "fifo" && postTiny != 0) || (policy != "fifo" && postTiny != probes) ||
				(policy == "unbounded" && distant != probes) || (policy != "unbounded" && distant != 0) {
				t.Fatalf("unexpected hit counts %d/%d/%d", postTiny, distant, recent)
			}
			t.Logf("CLONE_SCALE policy=%s tiny=%d wall_ms=%.3f cpu_ms=%.3f retained_bytes=%d allocated_bytes=%d entries=%d probes=%d after_tiny_hits=%d distant_hits=%d recent_hits=%d",
				policy, tinyCount, elapsed.Seconds()*1000, cpu.Seconds()*1000, retained, after.TotalAlloc-before.TotalAlloc, entries, probes, postTiny, distant, recent)
		})
	}
}
