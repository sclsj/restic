package repository

import (
	"bytes"
	"context"
	"io"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/restic/restic/internal/backend"
	"github.com/restic/restic/internal/restic"
)

type countTreePackBackend struct {
	backend.Backend
	loads atomic.Int64
}

func (b *countTreePackBackend) Load(ctx context.Context, h backend.Handle, length int, offset int64, fn func(io.Reader) error) error {
	if h.Type == backend.PackFile {
		b.loads.Add(1)
	}
	return b.Backend.Load(ctx, h, length, offset, fn)
}

func TestBackupTreeCacheAcrossRepositoryReopen(t *testing.T) {
	r, be := TestRepositoryWithBackend(t, nil, 2, Options{})
	name := filepath.Join(t.TempDir(), "metadata")
	openSmallCache(t, r, name)
	raw := []byte(`{"nodes":[]}`)
	id := restic.Hash(raw)
	err := r.WithBlobUploader(t.Context(), func(ctx context.Context, u restic.BlobSaverWithAsync) error {
		_, _, _, err := u.SaveBlob(ctx, restic.TreeBlob, raw, id, false)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	b := &countTreePackBackend{Backend: be}
	reopened := TestOpenBackend(t, b)
	if err := reopened.LoadIndex(t.Context(), restic.NoopTerminalCounterFactory); err != nil {
		t.Fatal(err)
	}
	r.CloseBackupTreeCache()
	openSmallCache(t, reopened, name)
	bh := restic.BlobHandle{Type: restic.TreeBlob, ID: id}
	got, err := reopened.LoadBlob(t.Context(), bh, nil)
	if err != nil || !bytes.Equal(got, raw) || b.loads.Load() != 0 {
		t.Fatalf("cache hit: loads=%d data=%q err=%v", b.loads.Load(), got, err)
	}
	if hits, misses, n, enabled := reopened.BackupTreeCacheStats(); !enabled || hits != 1 || misses != 0 || n != uint64(len(raw)) {
		t.Fatalf("unexpected cache counters %d %d %d %v", hits, misses, n, enabled)
	}
	// Local metadata must not be stored as plaintext.
	pos, cipher := cachedRecord(t, reopened.metadata, treeRegion, id)
	if bytes.Contains(cipher, raw) {
		t.Fatal("missing or plaintext cache")
	}
	cipher[len(cipher)-1] ^= 1
	if _, err := reopened.metadata.file.WriteAt(cipher, pos); err != nil {
		t.Fatal(err)
	}
	got, err = reopened.LoadBlob(t.Context(), bh, nil)
	if err != nil || !bytes.Equal(got, raw) || b.loads.Load() == 0 {
		t.Fatal("corrupt cache did not fall back")
	}
	loads := b.loads.Load()
	if _, err := reopened.LoadBlob(t.Context(), bh, nil); err != nil || b.loads.Load() != loads {
		t.Fatal("cache did not repair")
	}
	// A different authentic ciphertext must not be accepted for this tree ID.
	wrong := append([]byte(nil), raw...)
	wrong[0] ^= 1
	reopened.metadata.store(treeRegion, id, wrong, true)
	loads = b.loads.Load()
	got, err = reopened.LoadBlob(t.Context(), bh, nil)
	if err != nil || !bytes.Equal(got, raw) || b.loads.Load() <= loads {
		t.Fatal("authentic wrong-content cache was accepted")
	}
	reopened.clearIndex()
	if _, err := reopened.LoadBlob(t.Context(), bh, nil); err == nil {
		t.Fatal("cache authorized a blob absent from current index")
	}
}
