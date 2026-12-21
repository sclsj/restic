package repository

import (
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"

	"github.com/restic/restic/internal/lockfile"
	"github.com/restic/restic/internal/restic"
	"golang.org/x/crypto/chacha20poly1305"
)

// One sparse file, two independent circular logs. Reading through a large
// parent must not evict all its validated summaries. The fixed-size index
// bounds both startup I/O and heap, independent of the number of files.
// Each log admits at most one capacity of writes per backup.
const (
	cacheMagic     = "restic-metadata-v2\n"
	treeRegion     = 0
	summaryRegion  = 1
	indexSlots     = 1 << 17
	slotBytes      = 16
	indexBytes     = 8 + 2*indexSlots*slotBytes
	cacheOverhead  = chacha20poly1305.NonceSizeX + chacha20poly1305.Overhead
	metadataStart  = uint32(len(cacheMagic) + indexBytes + cacheOverhead)
	treeEnd        = 96 << 20
	metadataEnd    = 512 << 20
	maxCacheRecord = 8 << 20
)

type metadataLog struct {
	start, end, remaining uint32
}

type metadataCache struct {
	mu                         sync.Mutex
	file                       *os.File
	aead                       cipher.AEAD
	index                      []byte
	logs                       [2]metadataLog
	dirty                      bool
	summaryHits, summaryMisses atomic.Uint64
}

var cacheOrder = binary.LittleEndian

// EnableBackupTreeCache runs before repository workers start. A busy or
// unavailable local cache is optional and cannot affect backup correctness.
func (r *Repository) EnableBackupTreeCache() error {
	if r.cache == nil || r.metadata != nil {
		return nil
	}
	return r.openMetadataCache(filepath.Join(r.cache.BaseDir(), r.cfg.ID.String(), "backup-metadata-v2"), treeEnd, metadataEnd)
}

func (r *Repository) openMetadataCache(name string, split, limit uint32) error {
	if r.key == nil || split <= metadataStart || limit <= split || limit > metadataEnd {
		return fmt.Errorf("invalid metadata cache configuration")
	}
	key, err := hkdf.Key(sha256.New, r.key.EncryptionKey[:], r.cfg.ID[:], cacheMagic, chacha20poly1305.KeySize)
	if err != nil {
		return err
	}
	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		return err
	}
	f, err := lockfile.Acquire(name)
	if err != nil {
		return err
	}
	defer func() {
		if r.metadata == nil {
			_ = f.Close()
		}
	}()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	m := &metadataCache{file: f, aead: aead, logs: [2]metadataLog{{metadataStart, split, split - metadataStart}, {split, limit, limit - split}}}
	if st.Size() == 0 {
		if _, err = f.WriteAt([]byte(cacheMagic), 0); err != nil {
			return err
		}
	} else {
		b := make([]byte, len(cacheMagic))
		if _, err = f.ReadAt(b, 0); err != nil || string(b) != cacheMagic || st.Size() > int64(limit) {
			return fmt.Errorf("unrecognized local metadata cache")
		}
		if st.Size() >= int64(metadataStart) {
			raw := make([]byte, indexBytes+cacheOverhead)
			if _, err = f.ReadAt(raw, int64(len(cacheMagic))); err == nil {
				m.index = m.open(raw, []byte(cacheMagic), nil)
			}
		}
	}
	if len(m.index) != indexBytes {
		m.index = make([]byte, indexBytes)
	}
	r.metadata = m
	return nil
}

// CloseBackupTreeCache runs after workers exit. An interrupted or torn
// index update loses cache hits only. Each record is independently sealed.
func (r *Repository) CloseBackupTreeCache() {
	m := r.metadata
	if m == nil {
		return
	}
	if m.dirty {
		_, _ = m.file.WriteAt(m.seal(m.index, []byte(cacheMagic)), int64(len(cacheMagic)))
	}
	_ = m.file.Close()
	r.metadata = nil
}

func (m *metadataCache) seal(plain, ad []byte) []byte {
	raw := make([]byte, m.aead.NonceSize(), len(plain)+cacheOverhead)
	rand.Read(raw)
	return m.aead.Seal(raw, raw, plain, ad)
}

func (m *metadataCache) open(raw, ad, buf []byte) []byte {
	n := m.aead.NonceSize()
	if len(raw) < cacheOverhead {
		return nil
	}
	plain, err := m.aead.Open(buf[:0], raw[:n], raw[n:], ad)
	if err != nil {
		return nil
	}
	return plain
}

// Probe a bounded number of independent slots before eviction. An odd
// stride visits distinct slots in the power-of-two table. Slots are never
// cleared individually, so the first empty slot ends a lookup.
func (m *metadataCache) slot(kind int, id restic.ID) []byte {
	i := cacheOrder.Uint32(id[:4])
	step := cacheOrder.Uint32(id[12:16]) | 1
	tag := cacheOrder.Uint64(id[4:12])
	var first []byte
	for range 4 {
		start := 8 + (kind*indexSlots+int(i%indexSlots))*slotBytes
		slot := m.index[start : start+slotBytes]
		if cacheOrder.Uint32(slot[12:]) == 0 || cacheOrder.Uint64(slot) == tag {
			return slot
		}
		if first == nil {
			first = slot
		}
		i += step
	}
	return first
}

// The tag only avoids pointless reads. The complete ID and record kind
// are authenticated, including after collisions, wraparound or a crash.
func cacheIdentity(kind int, id restic.ID) []byte {
	return append(id[:], byte(kind))
}

func (m *metadataCache) load(kind int, id restic.ID, size uint, buf []byte) []byte {
	m.mu.Lock()
	slot := m.slot(kind, id)
	pos, n := cacheOrder.Uint32(slot[8:]), cacheOrder.Uint32(slot[12:])
	log := m.logs[kind]
	if cacheOrder.Uint64(slot) != cacheOrder.Uint64(id[4:12]) || n <= cacheOverhead || n > maxCacheRecord+cacheOverhead ||
		pos < log.start || pos >= log.end || n > log.end-pos || (kind == treeRegion && uint(n-cacheOverhead) != size) {
		m.mu.Unlock()
		return nil
	}
	raw := make([]byte, int(n))
	_, err := m.file.ReadAt(raw, int64(pos))
	m.mu.Unlock()
	if err != nil {
		return nil
	}
	return m.open(raw, cacheIdentity(kind, id), buf)
}

func (m *metadataCache) store(kind int, id restic.ID, plain []byte, replace bool) {
	if len(plain) == 0 || len(plain) > maxCacheRecord {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	log := &m.logs[kind]
	n := uint32(len(plain) + cacheOverhead)
	if n > log.remaining {
		return
	}
	slot := m.slot(kind, id)
	tag := cacheOrder.Uint64(id[4:12])
	if !replace && cacheOrder.Uint64(slot) == tag && cacheOrder.Uint32(slot[12:]) == n {
		return
	}
	cursor := m.index[kind*4 : kind*4+4]
	pos := cacheOrder.Uint32(cursor)
	if pos < log.start || pos > log.end-n {
		pos = log.start
	}
	raw := m.seal(plain, cacheIdentity(kind, id))
	if _, err := m.file.WriteAt(raw, int64(pos)); err != nil {
		log.remaining = 0
		return
	}
	log.remaining -= n
	cacheOrder.PutUint64(slot, tag)
	cacheOrder.PutUint32(slot[8:], pos)
	cacheOrder.PutUint32(slot[12:], n)
	cacheOrder.PutUint32(cursor, pos+n)
	m.dirty = true
}

func (r *Repository) loadCachedTree(id restic.ID, size uint, buf []byte) ([]byte, bool) {
	plain := r.metadata.load(treeRegion, id, size, buf)
	if plain == nil || uint(len(plain)) != size || restic.Hash(plain) != id {
		return nil, false
	}
	return plain, true
}

func (r *Repository) storeCachedTree(id restic.ID, plain []byte, replace bool) {
	if len(plain) <= maxCacheRecord && restic.Hash(plain) == id {
		r.metadata.store(treeRegion, id, plain, replace)
	}
}

func (r *Repository) BackupTreeCacheStats() (hits, misses, bytes uint64, enabled bool) {
	return r.treeCacheHits.Load(), r.treeCacheMisses.Load(), r.treeCacheBytes.Load(), r.metadata != nil
}

func (r *Repository) BackupSummaryCacheStats() (hits, misses uint64) {
	if r.metadata == nil {
		return 0, 0
	}
	return r.metadata.summaryHits.Load(), r.metadata.summaryMisses.Load()
}

func (r *Repository) BackupSubtreeSummaryEnabled() bool { return r.metadata != nil }

func (r *Repository) LoadBackupSubtreeSummary(id restic.ID) []byte {
	if r.metadata == nil {
		return nil
	}
	b := r.metadata.load(summaryRegion, id, 0, nil)
	if b == nil {
		r.metadata.summaryMisses.Add(1)
	} else {
		r.metadata.summaryHits.Add(1)
	}
	return b
}

func (r *Repository) StoreBackupSubtreeSummary(id restic.ID, payload []byte) {
	if r.metadata != nil {
		r.metadata.store(summaryRegion, id, payload, true)
	}
}
