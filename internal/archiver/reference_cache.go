package archiver

import (
	"context"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"sync"

	"github.com/restic/restic/internal/lockfile"
	"github.com/restic/restic/internal/repository/crypto"
	"github.com/restic/restic/internal/repository/index"
	"github.com/restic/restic/internal/restic"
	"golang.org/x/crypto/chacha20poly1305"
)

const (
	referenceCacheName    = "backup-reference-checks-v1"
	referenceMagic        = "restic-reference-checks-v1\n"
	maxValidatedSummaries = 65536
	minValidatedRefs      = 64
)

type validationSource interface {
	persistedIndex
	PersistedValidationState() (*index.ValidationEpoch, restic.IDs)
}

// ReferenceCache remembers only successful persisted membership and length
// checks. It never authorizes a source skip or supplies a summary itself.
type ReferenceCache struct {
	mu                          sync.Mutex
	file                        *os.File
	aead                        cipher.AEAD
	source                      validationSource
	epoch                       *index.ValidationEpoch
	savedCount                  int
	verified                    map[restic.ID]struct{}
	hits, checked, saved, added uint64
}

// OpenReferenceCache runs after repository index loading, before workers.
// A missing, torn or stale record simply starts with no successful checks.
func OpenReferenceCache(base string, cfg restic.Config, key *crypto.Key, source validationSource) (*ReferenceCache, error) {
	if base == "" || !reflect.ValueOf(source).Comparable() {
		return nil, nil
	}
	epoch, ids := source.PersistedValidationState()
	if epoch == nil || len(ids) == 0 || cfg.ID.IsNull() || key == nil || !key.Valid() {
		return nil, nil
	}
	info := fmt.Sprintf("%s/%s/repo-v%d", referenceCacheName, index.CacheDecoder, cfg.Version)
	k, err := hkdf.Key(sha256.New, key.EncryptionKey[:], cfg.ID[:], info, chacha20poly1305.KeySize)
	if err != nil {
		return nil, err
	}
	aead, err := chacha20poly1305.NewX(k)
	if err != nil {
		return nil, err
	}
	f, err := lockfile.Acquire(filepath.Join(base, cfg.ID.String(), referenceCacheName))
	if err != nil {
		return nil, err
	}
	c := &ReferenceCache{file: f, aead: aead, source: source, epoch: epoch, savedCount: len(ids), verified: make(map[restic.ID]struct{})}
	if err := c.load(ids); err != nil {
		_ = f.Close()
		return nil, err
	}
	return c, nil
}

// Index files are immutable and content addressed. Parallel loading changes
// their order, so bind to the sorted full IDs, never just a count or prefix.
func validationManifest(ids restic.IDs) []byte {
	ids = slices.Clone(ids)
	sort.Sort(ids)
	h := sha256.New()
	for i := range ids {
		h.Write(ids[i][:])
	}
	return h.Sum(nil)
}

func (c *ReferenceCache) load(ids restic.IDs) error {
	st, err := c.file.Stat()
	if err != nil {
		return err
	}
	if st.Size() == 0 {
		return nil
	}
	var header [len(referenceMagic)]byte
	if _, err := c.file.ReadAt(header[:], 0); err != nil || string(header[:]) != referenceMagic {
		return fmt.Errorf("unrecognized reference cache header")
	}
	overhead := int64(len(referenceMagic) + c.aead.NonceSize() + c.aead.Overhead())
	if st.Size() <= overhead || st.Size() > overhead+32*maxValidatedSummaries {
		return nil
	}
	buf := make([]byte, st.Size()-int64(len(referenceMagic)))
	if _, err := c.file.ReadAt(buf, int64(len(referenceMagic))); err != nil {
		return err
	}
	n := c.aead.NonceSize()
	b, err := c.aead.Open(buf[n:n], buf[:n], buf[n:], validationManifest(ids))
	if err != nil || len(b)%32 != 0 {
		return nil
	}
	for len(b) > 0 {
		c.verified[restic.ID(b[:32])] = struct{}{}
		b = b[32:]
	}
	return nil
}

// The first index only grows during backup. Rebind to newly published
// files on close, but never carry results across a reset or a conflicting
// duplicate size. An external change between processes misses on open.
func (c *ReferenceCache) save() error {
	epoch, ids := c.source.PersistedValidationState()
	if epoch != c.epoch || len(c.verified) == 0 || (c.saved == c.added && len(ids) == c.savedCount) {
		return nil
	}
	n := c.aead.NonceSize()
	buf := make([]byte, n, n+32*len(c.verified)+c.aead.Overhead())
	rand.Read(buf)
	for id := range c.verified {
		buf = append(buf, id[:]...)
	}
	buf = c.aead.Seal(buf[:n], buf[:n], buf[n:], validationManifest(ids))
	if _, err := c.file.WriteAt([]byte(referenceMagic), 0); err != nil {
		return err
	}
	if _, err := c.file.WriteAt(buf, int64(len(referenceMagic))); err != nil {
		return err
	}
	if err := c.file.Truncate(int64(len(referenceMagic) + len(buf))); err != nil {
		return err
	}
	c.saved, c.savedCount = c.added, len(ids)
	return nil
}

func (c *ReferenceCache) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	err := c.save()
	if closeErr := c.file.Close(); err == nil {
		err = closeErr
	}
	return err
}

func (c *ReferenceCache) Stats() (hits, checked uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hits, c.checked
}

// The caller has already authenticated and decoded raw and checked that the
// root tree matches the requested tree. Hash the entire encoding, including
// every blob type, ID, length and counter. Never bless pending uploads.
func (c *ReferenceCache) verify(ctx context.Context, repo persistedIndex, raw []byte, s *subtreeSummary) bool {
	if ctx.Err() != nil {
		return false
	}
	var digest restic.ID
	if c != nil && len(s.Refs) >= minValidatedRefs && repo == c.source {
		if epoch, _ := c.source.PersistedValidationState(); epoch == c.epoch {
			digest = restic.Hash(raw)
			c.mu.Lock()
			_, hit := c.verified[digest]
			if hit {
				c.hits++
			} else {
				c.checked++
			}
			c.mu.Unlock()
			if hit {
				return ctx.Err() == nil
			}
		}
	}
	for _, ref := range s.Refs {
		if ctx.Err() != nil {
			return false
		}
		size, ok := repo.LookupPersistedBlobSize(ref.Handle)
		if !ok || size != ref.Size {
			return false
		}
	}
	if !digest.IsNull() && ctx.Err() == nil {
		c.mu.Lock()
		if _, ok := c.verified[digest]; !ok {
			if len(c.verified) >= maxValidatedSummaries {
				for old := range c.verified {
					delete(c.verified, old)
					break
				}
			}
			c.verified[digest] = struct{}{}
			c.added++
			// A hard interruption can lose recent hits. Bound periodic writes
			// by saving only at powers of two up to the capacity.
			if c.added >= 1024 && c.added <= maxValidatedSummaries && c.added&(c.added-1) == 0 {
				_ = c.save()
			}
		}
		c.mu.Unlock()
	}
	return ctx.Err() == nil
}

// loadCached is reached only after the filesystem change checks. Keep the
// ordinary loader path for repositories without persisted index access.
func (s *subtreeSummary) loadCached(ctx context.Context, repo restic.Loader, id restic.ID, raw []byte, cache *ReferenceCache) bool {
	if ctx.Err() != nil || !s.decode(raw) || s.Tree != id {
		return false
	}
	p, ok := repo.(persistedIndex)
	if cache == nil || !ok {
		return s.valid(ctx, repo, id)
	}
	for _, ref := range s.Refs {
		if ref.Handle.Type == restic.TreeBlob && ref.Handle.ID == id {
			return cache.verify(ctx, p, raw, s)
		}
	}
	return false
}
