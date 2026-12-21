package repository

import (
	"bytes"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/restic/restic/internal/restic"
)

func openSmallCache(t *testing.T, r *Repository, name string) {
	t.Helper()
	if err := r.openMetadataCache(name, metadataStart+8192, metadataStart+16384); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.CloseBackupTreeCache)
}

func cachedRecord(t *testing.T, m *metadataCache, kind int, id restic.ID) (int64, []byte) {
	t.Helper()
	s := m.slot(kind, id)
	pos := int64(cacheOrder.Uint32(s[8:]))
	raw := make([]byte, cacheOrder.Uint32(s[12:]))
	if len(raw) == 0 {
		t.Fatal("record absent")
	}
	if _, err := m.file.ReadAt(raw, pos); err != nil {
		t.Fatal(err)
	}
	return pos, raw
}

func TestSubtreeSummaryCacheIdentityAndCorruption(t *testing.T) {
	r, be := TestRepositoryWithBackend(t, nil, 2, Options{})
	name := filepath.Join(t.TempDir(), "metadata")
	openSmallCache(t, r, name)
	a := restic.Hash([]byte("tree A"))
	b := a
	b[31] ^= 1 // identical table slot and short tag, different full content ID
	payload := []byte("private summary metadata")
	r.StoreBackupSubtreeSummary(a, payload)
	if !bytes.Equal(r.LoadBackupSubtreeSummary(a), payload) {
		t.Fatal("summary missing")
	}
	if r.LoadBackupSubtreeSummary(b) != nil {
		t.Fatal("wrong tree summary accepted")
	}
	if err := TestOpenBackend(t, be).openMetadataCache(name, metadataStart+8192, metadataStart+16384); err == nil {
		t.Fatal("second writer acquired cache")
	}
	r.CloseBackupTreeCache()
	disk, err := os.ReadFile(name)
	if err != nil || bytes.Contains(disk, payload) || bytes.Contains(disk, a[:12]) {
		t.Fatal("missing or plaintext cache")
	}
	reopened := TestOpenBackend(t, be)
	openSmallCache(t, reopened, name)
	if !bytes.Equal(reopened.LoadBackupSubtreeSummary(a), payload) {
		t.Fatal("summary missing after reopen")
	}
	m := reopened.metadata
	pos, raw := cachedRecord(t, m, summaryRegion, a)
	if m.open(raw, cacheIdentity(treeRegion, a), nil) != nil {
		t.Fatal("summary accepted as tree")
	}
	raw[len(raw)-1] ^= 1
	if _, err := m.file.WriteAt(raw, pos); err != nil {
		t.Fatal(err)
	}
	if reopened.LoadBackupSubtreeSummary(a) != nil {
		t.Fatal("corrupt summary accepted")
	}
	reopened.StoreBackupSubtreeSummary(a, payload)
	reopened.CloseBackupTreeCache()
	other := TestRepository(t)
	openSmallCache(t, other, name)
	if other.LoadBackupSubtreeSummary(a) != nil {
		t.Fatal("cache crossed repository boundary")
	}
	other.CloseBackupTreeCache()
	f, err := os.OpenFile(name, os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.WriteAt([]byte("damaged index"), int64(len(cacheMagic))); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	openSmallCache(t, reopened, name)
	if reopened.LoadBackupSubtreeSummary(a) != nil {
		t.Fatal("accepted torn table")
	}
	reopened.StoreBackupSubtreeSummary(a, payload)
	if !bytes.Equal(reopened.LoadBackupSubtreeSummary(a), payload) {
		t.Fatal("unable to repair cache")
	}
}

func TestBoundedMetadataCacheWrapAndConcurrency(t *testing.T) {
	r := TestRepository(t)
	if err := r.EnableBackupTreeCache(); err != nil || r.metadata != nil {
		t.Fatal("enabled without ordinary cache")
	}
	name := filepath.Join(t.TempDir(), "metadata")
	a, b := restic.Hash([]byte("a")), restic.Hash([]byte("b"))
	payload := bytes.Repeat([]byte("x"), 5000)
	openSmallCache(t, r, name)
	r.StoreBackupSubtreeSummary(a, payload)
	r.StoreBackupSubtreeSummary(b, payload)
	if r.LoadBackupSubtreeSummary(b) != nil {
		t.Fatal("exceeded per-run write budget")
	}
	r.CloseBackupTreeCache()
	openSmallCache(t, r, name)
	r.StoreBackupSubtreeSummary(b, payload)
	if r.LoadBackupSubtreeSummary(a) != nil || !bytes.Equal(r.LoadBackupSubtreeSummary(b), payload) {
		t.Fatal("stale pointer accepted after wrap")
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(worker byte) {
			defer wg.Done()
			for j := 0; j < 80; j++ {
				p := []byte{worker, byte(j)}
				id := restic.Hash(p)
				r.storeCachedTree(id, p, false)
				if got, ok := r.loadCachedTree(id, 2, nil); ok && !bytes.Equal(got, p) {
					t.Error("incorrect cache hit")
				}
				if !bytes.Equal(r.LoadBackupSubtreeSummary(b), payload) {
					t.Error("tree churn evicted summary")
				}
			}
		}(byte(i))
	}
	wg.Wait()
	r.CloseBackupTreeCache()
	st, err := os.Stat(name)
	if err != nil || st.Size() > int64(metadataStart+16384) {
		t.Fatalf("unbounded cache: %v %v", st, err)
	}
}

func TestMetadataCacheLeavesUnknownFilesAlone(t *testing.T) {
	r := TestRepository(t)
	name := filepath.Join(t.TempDir(), "other-file")
	contents := []byte("unrelated private state")
	if err := os.WriteFile(name, contents, 0600); err != nil {
		t.Fatal(err)
	}
	if r.openMetadataCache(name, treeEnd, metadataEnd) == nil {
		t.Fatal("accepted unrelated file")
	}
	got, err := os.ReadFile(name)
	if err != nil || !bytes.Equal(got, contents) {
		t.Fatal("modified unrelated file")
	}
}

func TestMetadataCacheBoundedProbes(t *testing.T) {
	r := TestRepository(t)
	name := filepath.Join(t.TempDir(), "collision")
	openSmallCache(t, r, name)
	var ids [5]restic.ID
	for i := range ids {
		ids[i][4] = byte(i + 1) // same initial slot and stride, distinct tags
		r.StoreBackupSubtreeSummary(ids[i], ids[i][:])
		if i == 3 {
			for _, id := range ids[:4] {
				if !bytes.Equal(r.LoadBackupSubtreeSummary(id), id[:]) {
					t.Fatal("early eviction")
				}
			}
		}
	}
	r.CloseBackupTreeCache()
	openSmallCache(t, r, name)
	if r.LoadBackupSubtreeSummary(ids[0]) != nil {
		t.Fatal("expected bounded eviction")
	}
	for _, id := range ids[1:] {
		if !bytes.Equal(r.LoadBackupSubtreeSummary(id), id[:]) {
			t.Fatal("alternate slot lost across reopen")
		}
	}
}
