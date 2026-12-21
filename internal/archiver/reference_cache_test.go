//go:build darwin || linux

package archiver

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/restic/restic/internal/repository/crypto"
	"github.com/restic/restic/internal/repository/index"
	"github.com/restic/restic/internal/restic"
)

type validationFixture struct {
	restic.Loader
	ids     restic.IDs
	epoch   *index.ValidationEpoch
	missing restic.BlobHandle
	calls   atomic.Int64
}

func (r *validationFixture) PersistedValidationState() (*index.ValidationEpoch, restic.IDs) {
	return r.epoch, r.ids
}

// Pending data is visible only to the ordinary lookup.
func (r *validationFixture) LookupBlobSize(restic.BlobHandle) (uint, bool) { return 42, true }
func (r *validationFixture) LookupPersistedBlobSize(h restic.BlobHandle) (uint, bool) {
	r.calls.Add(1)
	return 42, h != r.missing
}

func TestReferenceCache(t *testing.T) {
	key := crypto.NewRandomKey()
	base := t.TempDir()
	cfg := restic.Config{ID: restic.NewRandomID(), Version: 2}
	path := filepath.Join(base, cfg.ID.String(), referenceCacheName)
	a, b, d := restic.NewRandomID(), restic.NewRandomID(), restic.NewRandomID()
	r := &validationFixture{epoch: new(index.ValidationEpoch), ids: restic.IDs{a}}
	open := func(k *crypto.Key) *ReferenceCache {
		t.Helper()
		c, err := OpenReferenceCache(base, cfg, k, r)
		if err != nil || c == nil {
			t.Fatalf("open: %v", err)
		}
		return c
	}
	closeCache := func(c *ReferenceCache) {
		t.Helper()
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
	}
	s := subtreeSummary{Version: subtreeSummaryVersion, Tree: restic.NewRandomID()}
	for range minValidatedRefs - 1 {
		s.Refs = append(s.Refs, subtreeRef{restic.NewRandomBlobHandle(), 42})
	}
	s.Refs = append(s.Refs, subtreeRef{restic.BlobHandle{Type: restic.TreeBlob, ID: s.Tree}, 42})
	raw := s.encode()
	load := func(c *ReferenceCache, raw []byte) bool {
		var got subtreeSummary
		return got.loadCached(t.Context(), r, s.Tree, raw, c)
	}
	c := open(key)
	if other, err := OpenReferenceCache(base, cfg, key, r); err == nil || other != nil {
		t.Fatal("second writer allowed")
	}
	r.missing = s.Refs[3].Handle
	if load(c, raw) || load(c, raw) {
		t.Fatal("promoted missing or pending blob")
	}
	r.missing = restic.BlobHandle{}
	r.calls.Store(0)
	if !load(c, raw) || r.calls.Load() != int64(len(s.Refs)) {
		t.Fatal("first validation skipped references")
	}
	r.ids = restic.IDs{a, b}
	closeCache(c)
	encoded, err := os.ReadFile(path)
	digest := restic.Hash(raw)
	if err != nil || bytes.Contains(encoded, digest[:]) {
		t.Fatalf("cache not encrypted: %v", err)
	}
	r.epoch = new(index.ValidationEpoch)
	r.ids = restic.IDs{b, a}
	c = open(key)
	r.calls.Store(0)
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			if !load(c, raw) {
				t.Error("reopen miss")
			}
		})
	}
	wg.Wait()
	if hits, misses := c.Stats(); hits != 16 || misses != 0 || r.calls.Load() != 0 {
		t.Fatalf("hits=%d misses=%d calls=%d", hits, misses, r.calls.Load())
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var got subtreeSummary
	if got.loadCached(ctx, r, s.Tree, raw, c) || got.loadCached(t.Context(), r, a, raw, c) || load(c, raw[:len(raw)-1]) {
		t.Fatal("invalid or cancelled hit")
	}
	s.Refs[0].Size++
	if load(c, s.encode()) {
		t.Fatal("accepted changed size")
	}
	s.Refs[0].Size--
	s.Refs[len(s.Refs)-1].Handle.Type = restic.DataBlob
	if load(c, s.encode()) {
		t.Fatal("accepted missing tree root")
	}
	r.missing = s.Refs[3].Handle
	r.epoch = new(index.ValidationEpoch)
	if load(c, raw) {
		t.Fatal("accepted reset index")
	}
	closeCache(c)
	checkMiss := func(k *crypto.Key) {
		t.Helper()
		c := open(k)
		r.calls.Store(0)
		if load(c, raw) || r.calls.Load() == 0 {
			t.Fatal("stale validation reused")
		}
		closeCache(c)
	}
	for _, ids := range []restic.IDs{{a}, {a, d}, {a, b, d}} {
		r.ids = ids
		checkMiss(key)
	}
	r.ids = restic.IDs{a, b}
	checkMiss(crypto.NewRandomKey())
	for _, bad := range [][]byte{encoded[:len(encoded)-1], append(bytes.Clone(encoded), 0)} {
		if err := os.WriteFile(path, bad, 0600); err != nil {
			t.Fatal(err)
		}
		checkMiss(key)
	}
	foreign := []byte("unrelated file")
	if err := os.WriteFile(path, foreign, 0600); err != nil {
		t.Fatal(err)
	}
	if c, err := OpenReferenceCache(base, cfg, key, r); err == nil || c != nil {
		t.Fatal("accepted unknown file")
	}
	if b, err := os.ReadFile(path); err != nil || !bytes.Equal(b, foreign) {
		t.Fatal("overwrote unknown file")
	}
}
