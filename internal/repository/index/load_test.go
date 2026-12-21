package index

import (
	"bytes"
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/restic/restic/internal/repository/pack"
	"github.com/restic/restic/internal/restic"
	rtest "github.com/restic/restic/internal/test"
)

type countedIndexFiles struct {
	files map[restic.ID][]byte
	reads atomic.Int32
}

func (r *countedIndexFiles) Connections() uint { return 2 }
func (r *countedIndexFiles) List(_ context.Context, _ restic.FileType, fn func(restic.ID, int64) error) error {
	for id, b := range r.files {
		if err := fn(id, int64(len(b))); err != nil {
			return err
		}
	}
	return nil
}
func (r *countedIndexFiles) LoadUnpacked(_ context.Context, _ restic.FileType, id restic.ID) ([]byte, error) {
	r.reads.Add(1)
	return r.files[id], nil
}

func TestStagedLoadAndIncrementalReads(t *testing.T) {
	ctx := t.Context()
	r := &countedIndexFiles{files: make(map[restic.ID][]byte)}
	mi := NewMasterIndex()
	h := restic.NewRandomBlobHandle()
	other := restic.NewRandomBlobHandle()
	blob := pack.Blob{BlobHandle: h, Offset: 1 << 27, Length: 1 << 25, UncompressedLength: 1 << 26}
	packID := restic.NewRandomID()
	add := func(id restic.ID, b ...pack.Blob) restic.ID {
		idx := NewIndex()
		idx.StorePack(id, b)
		var buf bytes.Buffer
		rtest.OK(t, idx.Encode(&buf))
		file := restic.NewRandomID()
		r.files[file] = buf.Bytes()
		return file
	}
	load := func(reads int32) {
		r.reads.Store(0)
		rtest.OK(t, mi.Load(ctx, r, restic.NoopCounter, nil))
		rtest.Equals(t, reads, r.reads.Load())
	}
	first := add(packID, blob)
	second := add(packID, blob)
	stop := errors.New("stop")
	calls := 0
	err := mi.Load(ctx, r, restic.NoopCounter, func(_ restic.ID, _ *Index, err error) error {
		calls++
		if calls == 2 {
			return stop
		}
		return err
	})
	if !errors.Is(err, stop) || len(mi.IDs()) != 0 || len(mi.Lookup(h)) != 0 {
		t.Fatalf("partially published failed load: %v", err)
	}
	load(2)
	rtest.Equals(t, 1, len(mi.Lookup(h)))
	rtest.Equals(t, blob, mi.Lookup(h)[0].Blob)
	load(0)
	set := NewAssociatedSet[int](mi)
	set.Set(h, 77)
	third := add(restic.NewRandomID(), blob, pack.Blob{BlobHandle: other, Length: 100})
	load(1)
	rtest.Equals(t, 2, len(mi.Lookup(h)))
	if value, ok := set.Get(h); !ok || value != 77 {
		t.Fatal("unstable index number")
	}
	delete(r.files, third)
	load(2)
	rtest.Equals(t, restic.NewIDSet(first, second), mi.IDs())
	if _, ok := mi.LookupPersistedSize(other); ok {
		t.Fatal("removed index still visible")
	}
	rtest.Equals(t, 1, len(mi.Lookup(h)))

	bad := restic.NewRandomID()
	r.files[bad] = []byte("{")
	if mi.Load(ctx, r, restic.NoopCounter, nil) == nil {
		t.Fatal("accepted broken index")
	}
	rtest.Equals(t, restic.NewIDSet(first, second), mi.IDs())
	// check and repair callbacks can still explicitly ignore damaged files.
	rtest.OK(t, mi.Load(ctx, r, restic.NoopCounter, func(id restic.ID, idx *Index, err error) error {
		if id != bad || idx != nil || err == nil {
			return errors.New("unexpected callback")
		}
		return nil
	}))
	rtest.Equals(t, restic.NewIDSet(first, second), mi.IDs())
}

func TestLoadCapacityHint(t *testing.T) {
	rtest.Equals(t, 0, loadCapacityHint(0, ^uint64(0)))
	rtest.Equals(t, 10000000, loadCapacityHint(800000, 200))
	rtest.Equals(t, 16, loadCapacityHint(1, ^uint64(0)))
	rtest.Equals(t, 1<<24, loadCapacityHint(^uint(0), ^uint64(0)))
}

func TestPersistedValidationState(t *testing.T) {
	mi := NewMasterIndex()
	h := restic.NewRandomBlobHandle()
	if !mi.AddPending(h, 100) {
		t.Fatal("pending")
	}
	publish := func(length, plain uint, expected int) {
		mi.storePack(restic.NewRandomID(), pack.Blobs{{BlobHandle: h, Length: length, UncompressedLength: plain}})
		idx := mi.finalizeNotFinalIndexes()[0]
		rtest.OK(t, idx.SetID(restic.NewRandomID()))
		if _, ids := mi.PersistedValidationState(); len(ids) != expected {
			t.Fatalf("unsaved index included: %v", ids)
		}
		rtest.OK(t, mi.MergeFinalIndexes())
	}
	publish(80, 100, 0)
	first, ids := mi.PersistedValidationState()
	if first == nil || len(ids) != 1 || cap(ids) != 1 {
		t.Fatal("first publication")
	}
	publish(85, 100, 1)
	if epoch, ids := mi.PersistedValidationState(); epoch != first || len(ids) != 2 {
		t.Fatal("compatible duplicate changed epoch")
	}
	publish(85, 101, 2)
	if epoch, _ := mi.PersistedValidationState(); epoch != nil {
		t.Fatal("ambiguous length allowed")
	}
	mi.clear()
	publish(80, 100, 0)
	if epoch, _ := mi.PersistedValidationState(); epoch == nil || epoch == first {
		t.Fatal("reused epoch after reset")
	}
}
