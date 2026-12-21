package repository

import (
	"context"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/restic/restic/internal/backend"
	"github.com/restic/restic/internal/backend/local"
	"github.com/restic/restic/internal/repository/crypto"
	"github.com/restic/restic/internal/repository/index"
	"github.com/restic/restic/internal/repository/pack"
	"github.com/restic/restic/internal/restic"
	rtest "github.com/restic/restic/internal/test"
)

// Exercise real compressed, encrypted repository indexes independently of the
// checkpoint benchmark. The fixture contains synthetic index records only.
// No pack payloads or snapshots are needed to measure loading and lookups.
const scaleData = 9_000_000
const scaleRecords = scaleData + 1_125_000 + 4500

func scaleBlob(i int) pack.Blob {
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], uint64(i))
	kind := restic.DataBlob
	if i >= scaleData {
		kind = restic.TreeBlob
	}
	pb := pack.Blob{BlobHandle: restic.BlobHandle{ID: restic.Hash(b[:]), Type: kind}, Length: 2048, UncompressedLength: 4096}
	if i%2 == 0 {
		pb.Length = uint(crypto.CiphertextLength(4096))
		pb.UncompressedLength = 0
	}
	return pb
}

func indexScalePath(t *testing.T) string {
	dir := os.Getenv("RESTIC_TEST_INDEX_SCALE_DIR")
	if dir == "" || os.Getenv("RESTIC_TEST_CHECKPOINT_SCALE") != "9000000" {
		t.Skip("large synthetic index workload")
	}
	return filepath.Join(dir, "synthetic-index-repo")
}

func TestCreateIndexNineMillion(t *testing.T) {
	path := indexScalePath(t)
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	be, err := local.Create(t.Context(), local.Config{Path: path, Connections: 2}, t.Logf)
	rtest.OK(t, err)
	defer be.Close()
	repo, _ := TestRepositoryWithBackend(t, be, 2, Options{})
	for base := 0; base < scaleRecords; base += 50000 {
		idx := index.NewIndex()
		for start := base; start < min(base+50000, scaleRecords); start += 1000 {
			blobs := make(pack.Blobs, 0, 1000)
			var offset uint
			for i := start; i < min(start+1000, scaleRecords); i++ {
				b := scaleBlob(i)
				b.Offset = offset
				offset += b.Length
				blobs = append(blobs, b)
			}
			idx.StorePack(restic.NewRandomID(), blobs)
		}
		idx.Finalize()
		_, err := idx.SaveIndex(t.Context(), &internalRepository{repo})
		rtest.OK(t, err)
	}
}

type indexReadCounter struct {
	backend.Backend
	reads atomic.Int64
}

func (c *indexReadCounter) Load(ctx context.Context, h backend.Handle, length int, offset int64, fn func(io.Reader) error) error {
	if h.Type == backend.IndexFile {
		c.reads.Add(1)
	}
	return c.Backend.Load(ctx, h, length, offset, fn)
}

func TestLoadIndexNineMillion(t *testing.T) {
	path := indexScalePath(t)
	be, err := local.Open(t.Context(), local.Config{Path: path, Connections: 2}, t.Logf)
	rtest.OK(t, err)
	defer be.Close()
	counter := &indexReadCounter{Backend: be}
	repo := TestOpenBackend(t, counter)
	heap := func() int64 {
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return int64(m.HeapAlloc)
	}
	before := heap()
	start := time.Now()
	rtest.OK(t, repo.LoadIndex(t.Context(), restic.NoopTerminalCounterFactory))
	cold := time.Since(start)
	retained := heap() - before
	reads := counter.reads.Swap(0)
	if reads != (scaleRecords+49999)/50000 {
		t.Fatalf("unexpected file count %d", reads)
	}
	start = time.Now()
	for i := range scaleRecords {
		b := scaleBlob(i)
		if n, ok := repo.LookupPersistedBlobSize(b.BlobHandle); !ok || n != 4096 {
			t.Fatalf("wrong size for %d: %d, %v", i, n, ok)
		}
		if i%997 == 0 {
			pbs := repo.idx.Lookup(b.BlobHandle)
			if len(pbs) != 1 || pbs[0].Length != b.Length || pbs[0].UncompressedLength != b.UncompressedLength {
				t.Fatalf("bad location for %d", i)
			}
		}
	}
	verify := time.Since(start)
	start = time.Now()
	rtest.OK(t, repo.LoadIndex(t.Context(), restic.NoopTerminalCounterFactory))
	reload := time.Since(start)
	runtime.KeepAlive(repo)
	t.Logf("INDEX_LOAD files=%d refs=%d reads=%d cold=%s retained_MiB=%.2f verify=%s reload=%s reload_reads=%d", scaleData, scaleRecords, reads, cold, float64(retained)/(1<<20), verify, reload, counter.reads.Load())
}
