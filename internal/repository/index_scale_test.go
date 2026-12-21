package repository

import (
	"context"
	"encoding/binary"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/restic/restic/internal/backend"
	"github.com/restic/restic/internal/backend/cache"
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
		// Alternate the actual Box and OneDriveB pack targets. The last
		// pack of each index can be shorter than the target.
		target := ProfileBox.PackSizeMiB << 20
		if (base/50000)%2 != 0 {
			target = ProfileOneDriveB.PackSizeMiB << 20
		}
		for i := base; i < min(base+50000, scaleRecords); {
			blobs := make(pack.Blobs, 0, target/3072+1)
			var offset uint
			for offset < target && i < min(base+50000, scaleRecords) {
				b := scaleBlob(i)
				b.Offset = offset
				offset += b.Length
				blobs = append(blobs, b)
				i++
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
	mode := os.Getenv("RESTIC_TEST_INDEX_MODE")
	cachePath := filepath.Join(filepath.Dir(path), "compact")
	if mode == "baseline" || mode == "baseline-prime" {
		cachePath = filepath.Join(filepath.Dir(path), "baseline")
	}
	if mode != "" {
		localCache, err := cache.New(repo.Config().ID.String(), cachePath)
		rtest.OK(t, err)
		repo.UseCache(localCache, t.Logf)
	}
	heap := func() int64 {
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return int64(m.HeapAlloc)
	}
	before := heap()
	start := time.Now()
	var stats IndexCacheStats
	if mode == "migrate" || mode == "restart" {
		stats, err = repo.LoadBackupIndex(t.Context(), restic.NoopTerminalCounterFactory, 512<<20)
		rtest.OK(t, err)
		rtest.OK(t, stats.Warning)
	} else {
		rtest.OK(t, repo.LoadIndex(t.Context(), restic.NoopTerminalCounterFactory))
	}
	cold := time.Since(start)
	retained := heap() - before
	reads := counter.reads.Swap(0)
	const files = (scaleRecords + 49999) / 50000
	if len(repo.idx.IDs()) != files {
		t.Fatal("incomplete repository index")
	}
	if mode == "" || mode == "prime" || mode == "baseline-prime" {
		if reads != files {
			t.Fatalf("unexpected initial reads %d", reads)
		}
	} else if reads != 0 {
		t.Fatalf("unexpected backend reads %d", reads)
	}
	if mode == "migrate" && stats.Stored != files || mode == "restart" && stats.Hits != files {
		t.Fatalf("incomplete compact cache %+v", stats)
	}
	if mode != "" {
		var size int64
		rtest.OK(t, filepath.WalkDir(filepath.Join(cachePath, repo.Config().ID.String(), "index"), func(path string, e fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !e.IsDir() {
				fi, err := e.Info()
				if err != nil {
					return err
				}
				size += fi.Size()
			}
			return nil
		}))
		if stats.Bytes > 512<<20 || stats.Bytes != 0 && size != 0 {
			t.Fatalf("cache size compact=%d raw=%d", stats.Bytes, size)
		}
		t.Logf("INDEX_CACHE mode=%s hits=%d stored=%d raw_MiB=%.2f compact_MiB=%.2f reads=%d startup=%s retained_MiB=%.2f", mode, stats.Hits, stats.Stored, float64(size)/(1<<20), float64(stats.Bytes)/(1<<20), reads, cold, float64(retained)/(1<<20))
		if mode == "prime" || mode == "baseline-prime" {
			return
		}
	}
	start = time.Now()
	var sawBox, sawOneDrive bool
	var offset, target uint
	for i := range scaleRecords {
		if i%50000 == 0 {
			target = []uint{32 << 20, 64 << 20}[(i/50000)%2]
			offset = 0
		}
		b := scaleBlob(i)
		b.Offset = offset
		offset += b.Length
		if offset >= target {
			offset = 0
		}
		if n, ok := repo.LookupPersistedBlobSize(b.BlobHandle); !ok || n != 4096 {
			t.Fatalf("wrong size for %d: %d, %v", i, n, ok)
		}
		if i%997 == 0 {
			pbs := repo.idx.Lookup(b.BlobHandle)
			if len(pbs) != 1 || pbs[0].Blob != b {
				t.Fatalf("bad location for %d", i)
			}
			sawBox = sawBox || b.Offset >= 31<<20 && b.Offset < 32<<20
			sawOneDrive = sawOneDrive || b.Offset >= 63<<20 && b.Offset < 64<<20
		}
	}
	if !sawBox || !sawOneDrive {
		t.Fatal("expected locations near both cloud pack boundaries")
	}
	verify := time.Since(start)
	start = time.Now()
	rtest.OK(t, repo.LoadIndex(t.Context(), restic.NoopTerminalCounterFactory))
	reload := time.Since(start)
	runtime.KeepAlive(repo)
	t.Logf("INDEX_LOAD files=%d refs=%d reads=%d cold=%s retained_MiB=%.2f verify=%s reload=%s reload_reads=%d", scaleData, scaleRecords, reads, cold, float64(retained)/(1<<20), verify, reload, counter.reads.Load())
}
