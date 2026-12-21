//go:build darwin || linux || freebsd || openbsd || netbsd || dragonfly || windows

package repository

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/restic/restic/internal/backend"
	"github.com/restic/restic/internal/backend/cache"
	"github.com/restic/restic/internal/repository/index"
	"github.com/restic/restic/internal/repository/pack"
	"github.com/restic/restic/internal/restic"
	rtest "github.com/restic/restic/internal/test"
)

func attachIndexCache(t *testing.T, r *Repository, base string) {
	t.Helper()
	c, err := cache.New(r.Config().ID.String(), base)
	rtest.OK(t, err)
	r.UseCache(c, t.Logf)
}

func saveFixtureIndex(t *testing.T, r *Repository, h restic.BlobHandle) restic.ID {
	t.Helper()
	idx := index.NewIndex()
	idx.StorePack(restic.NewRandomID(), pack.Blobs{{BlobHandle: h, Length: 100, UncompressedLength: 777}})
	idx.Finalize()
	id, err := idx.SaveIndex(t.Context(), &internalRepository{r})
	rtest.OK(t, err)
	return id
}

func TestBackupIndexCacheRestart(t *testing.T) {
	for _, version := range []uint{1, 2} {
		t.Run(string(rune('0'+version)), func(t *testing.T) {
			r, be := TestRepositoryWithBackend(t, nil, version, Options{})
			base := t.TempDir()
			dir := filepath.Join(base, r.Config().ID.String(), indexCacheDir)
			counter := &indexReadCounter{Backend: be}
			first, second := restic.NewRandomBlobHandle(), restic.NewRandomBlobHandle()
			save := func(h restic.BlobHandle) restic.ID {
				idx := index.NewIndex()
				idx.StorePack(restic.NewRandomID(), pack.Blobs{{BlobHandle: h, Length: 100}})
				idx.Finalize()
				id, err := idx.SaveIndex(t.Context(), &internalRepository{r})
				rtest.OK(t, err)
				return id
			}
			id := save(first)
			path := filepath.Join(dir, id.String()+".bin")
			open := func() *Repository {
				rr := TestOpenBackend(t, counter)
				attachIndexCache(t, rr, base)
				return rr
			}
			load := func(hits, stored int, wantReads int64) *Repository {
				t.Helper()
				rr := open()
				counter.reads.Store(0)
				s, err := rr.LoadBackupIndex(t.Context(), restic.NoopTerminalCounterFactory, 1<<20)
				rtest.OK(t, err)
				if s.Warning != nil || s.Hits != hits || s.Stored != stored || s.Misses != stored || counter.reads.Load() != wantReads {
					t.Fatalf("cache %+v reads=%d", s, counter.reads.Load())
				}
				return rr
			}
			// Upgrade a standard on-disk cache without another network read.
			ordinary := open()
			rtest.OK(t, ordinary.LoadIndex(t.Context(), restic.NoopTerminalCounterFactory))
			handle := backend.Handle{Type: backend.IndexFile, Name: id.String()}
			if !ordinary.Cache().Has(handle) {
				t.Fatal("missing raw fixture")
			}
			rr := load(0, 1, 0)
			if rr.Cache().Has(handle) {
				t.Fatal("redundant raw copy")
			}
			ciphertext, err := os.ReadFile(path)
			rtest.OK(t, err)
			if bytes.Contains(ciphertext, first.ID[:]) {
				t.Fatal("plaintext blob ID")
			}
			rr = load(1, 0, 0)
			rtest.Equals(t, ordinary.idx.Lookup(first), rr.idx.Lookup(first))
			otherID := save(second)
			otherPath := filepath.Join(dir, otherID.String()+".bin")
			rr = load(1, 1, 1)
			rtest.Equals(t, 1, len(rr.idx.Lookup(second)))
			// Swapping a valid ciphertext onto a different ID cannot substitute entries.
			rtest.OK(t, os.WriteFile(otherPath, ciphertext, 0600))
			rr = load(1, 1, 1)
			rtest.Equals(t, 1, len(rr.idx.Lookup(second)))
			ciphertext[len(ciphertext)-1] ^= 1
			rtest.OK(t, os.WriteFile(path, ciphertext, 0600))
			load(1, 1, 1)
			rtest.OK(t, os.Truncate(path, 7))
			rtest.OK(t, os.WriteFile(filepath.Join(dir, indexCacheTemp), []byte("torn"), 0600))
			load(1, 1, 1)
			// A listing change must invalidate cached membership.
			rtest.OK(t, be.Remove(t.Context(), handle))
			rr = load(1, 0, 0)
			if _, ok := rr.LookupPersistedBlobSize(first); ok {
				t.Fatal("stale blob survived removal")
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatal("obsolete record retained")
			}
			// Normal loads, including check/repair, can still use the repository format.
			counter.reads.Store(0)
			ordinary = open()
			rtest.OK(t, ordinary.LoadIndex(t.Context(), restic.NoopTerminalCounterFactory))
			rtest.Equals(t, int64(1), counter.reads.Load())
			rtest.Equals(t, ordinary.idx.Lookup(second), rr.idx.Lookup(second))
		})
	}
}

type failedIndexListing struct{ backend.Backend }

func (b failedIndexListing) List(ctx context.Context, typ backend.FileType, fn func(backend.FileInfo) error) error {
	if typ == backend.IndexFile {
		return errors.New("listing interrupted")
	}
	return b.Backend.List(ctx, typ, fn)
}

func TestBackupIndexCacheLimitAndFallback(t *testing.T) {
	r, be := TestRepositoryWithBackend(t, nil, 2, Options{})
	base := t.TempDir()
	dir := filepath.Join(base, r.Config().ID.String(), indexCacheDir)
	for range 12 {
		saveFixtureIndex(t, r, restic.NewRandomBlobHandle())
	}
	load := func(limit int64) IndexCacheStats {
		t.Helper()
		rr := TestOpenBackend(t, be)
		attachIndexCache(t, rr, base)
		s, err := rr.LoadBackupIndex(t.Context(), restic.NoopTerminalCounterFactory, limit)
		rtest.OK(t, err)
		rtest.Equals(t, 12, len(rr.idx.IDs()))
		return s
	}
	load(0)
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("disabled cache created files")
	}
	stats := load(1 << 20)
	rtest.Equals(t, 12, stats.Stored)
	failed := TestOpenBackend(t, failedIndexListing{be})
	attachIndexCache(t, failed, base)
	if _, err := failed.LoadBackupIndex(t.Context(), restic.NoopTerminalCounterFactory, 1); err == nil {
		t.Fatal("ignored listing error")
	}
	rtest.Equals(t, 12, load(1<<20).Hits)
	s := load(350)
	if s.Bytes > 350 || s.Hits == 0 || s.Hits == 12 || s.Warning != nil {
		t.Fatal(s)
	}
	entries, err := os.ReadDir(dir)
	rtest.OK(t, err)
	var size int64
	for _, e := range entries {
		fi, err := e.Info()
		rtest.OK(t, err)
		size += fi.Size()
	}
	rtest.Equals(t, s.Bytes, size)
	attachIndexCache(t, r, base)
	lock, err := r.openBackupIndexCache(350)
	rtest.OK(t, err)
	defer lock.close()
	busy := load(1 << 20)
	if busy.Warning == nil || busy.Hits != 0 {
		t.Fatal("busy cache must fall back")
	}
}
