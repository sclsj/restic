package repository

import (
	"context"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/restic/restic/internal/lockfile"
	"github.com/restic/restic/internal/repository/index"
	"github.com/restic/restic/internal/restic"
	"golang.org/x/crypto/chacha20poly1305"
)

const (
	indexCacheDir      = "backup-index-v1"
	indexCacheTemp     = "pending"
	indexCacheOverhead = chacha20poly1305.NonceSizeX + chacha20poly1305.Overhead
)

// IndexCacheStats describes the optional compact cache only. The normal
// backend cache still holds files that were not admitted.
type IndexCacheStats struct {
	Hits, Misses, Stored int
	Bytes                int64
	Warning              error
}

// backupIndexLoader exists only for one backup's startup. It never supplies
// a listing or a pack. The backend remains authoritative for both.
type backupIndexLoader struct {
	*Repository
	lock     *os.File
	dir, raw *os.Root
	aead     cipher.AEAD
	limit    int64

	mu    sync.Mutex
	sizes map[restic.ID]int64
	stats IndexCacheStats
}

// LoadBackupIndex uses the regular repository loading path with optional
// acceleration for individual files. Only repository failures are fatal.
func (r *Repository) LoadBackupIndex(ctx context.Context, p restic.TerminalCounterFactory, limit int64) (IndexCacheStats, error) {
	if r.cache == nil || limit <= 0 {
		return IndexCacheStats{}, r.LoadIndex(ctx, p)
	}
	c, err := r.openBackupIndexCache(limit)
	if err != nil {
		return IndexCacheStats{Warning: err}, r.LoadIndex(ctx, p)
	}
	defer c.close()
	err = r.loadIndexesFrom(ctx, p, c, nil)
	return c.stats, err
}

func (r *Repository) openBackupIndexCache(limit int64) (*backupIndexLoader, error) {
	base := filepath.Join(r.cache.BaseDir(), r.cfg.ID.String())
	info := fmt.Sprintf("%s/%s/repo-v%d", indexCacheDir, index.CacheDecoder, r.cfg.Version)
	key, err := hkdf.Key(sha256.New, r.key.EncryptionKey[:], r.cfg.ID[:], info, chacha20poly1305.KeySize)
	if err != nil {
		return nil, err
	}
	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		return nil, err
	}
	lock, err := lockfile.Acquire(filepath.Join(base, indexCacheDir+".lock"))
	if err != nil {
		return nil, err
	}
	c := &backupIndexLoader{Repository: r, lock: lock, aead: aead, limit: limit, sizes: make(map[restic.ID]int64)}
	ok := false
	defer func() {
		if !ok {
			c.close()
		}
	}()
	root, err := os.OpenRoot(base)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if err := root.Mkdir(indexCacheDir, 0700); err != nil && !os.IsExist(err) {
		return nil, err
	}
	st, err := root.Lstat(indexCacheDir)
	if err != nil || !st.IsDir() || st.Mode().Perm()&0077 != 0 {
		return nil, fmt.Errorf("expected a private compact index cache directory")
	}
	c.dir, err = root.OpenRoot(indexCacheDir)
	if err != nil {
		return nil, err
	}
	if st, err := root.Lstat("index"); err == nil && st.IsDir() {
		c.raw, _ = root.OpenRoot("index")
	}
	ok = true
	return c, nil
}

func (c *backupIndexLoader) close() {
	if c.raw != nil {
		_ = c.raw.Close()
	}
	if c.dir != nil {
		_ = c.dir.Close()
	}
	_ = c.lock.Close()
}

// List runs before any workers. Never evict on a partial or failed listing.
func (c *backupIndexLoader) List(ctx context.Context, typ restic.FileType, fn func(restic.ID, int64) error) error {
	if typ != restic.IndexFile {
		return c.Repository.List(ctx, typ, fn)
	}
	live := restic.NewIDSet()
	err := c.Repository.List(ctx, typ, func(id restic.ID, n int64) error {
		live.Insert(id)
		return fn(id, n)
	})
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := c.prepare(live); err != nil {
		c.stats.Warning = err
		// Unknown usage. Keep valid hits but disable new writes.
		c.limit = 0
	}
	return nil
}

func (c *backupIndexLoader) prepare(live restic.IDSet) error {
	entries, err := fs.ReadDir(c.dir.FS(), ".")
	if err != nil {
		return err
	}
	for _, e := range entries {
		name := e.Name()
		if name == indexCacheTemp {
			if err := c.dir.Remove(name); err != nil {
				return err
			}
			continue
		}
		id, err := restic.ParseID(strings.TrimSuffix(name, ".bin"))
		if err != nil || name != id.String()+".bin" {
			continue
		}
		st, err := e.Info()
		if err != nil {
			return err
		}
		n := st.Size()
		if !st.Mode().IsRegular() || !live.Has(id) || n < 12+indexCacheOverhead || n > index.MaxCacheFile+indexCacheOverhead || n > c.limit-c.stats.Bytes {
			if err := c.dir.Remove(name); err != nil {
				return err
			}
			continue
		}
		c.sizes[id] = n
		c.stats.Bytes += n
	}
	return nil
}

func (c *backupIndexLoader) read(id restic.ID, n int64) *index.Index {
	f, err := c.dir.Open(id.String() + ".bin")
	if err != nil {
		return nil
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() != n {
		return nil
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(f, buf); err != nil {
		return nil
	}
	nonce, payload := buf[:c.aead.NonceSize()], buf[c.aead.NonceSize():]
	plain, err := c.aead.Open(payload[:0], nonce, payload, id[:])
	if err != nil {
		return nil
	}
	return index.DecodeCache(plain, id)
}

func (c *backupIndexLoader) LoadIndexFile(ctx context.Context, id restic.ID) (*index.Index, error) {
	c.mu.Lock()
	n := c.sizes[id]
	c.mu.Unlock()
	if n > 0 {
		if idx := c.read(id, n); idx != nil {
			c.mu.Lock()
			c.stats.Hits++
			c.mu.Unlock()
			c.discardRaw(id)
			return idx, nil
		}
	}
	c.mu.Lock()
	c.stats.Misses++
	if n > 0 && c.sizes[id] == n {
		if err := c.dir.Remove(id.String() + ".bin"); err != nil {
			c.stats.Warning = err
			c.limit = 0
		} else {
			delete(c.sizes, id)
			c.stats.Bytes -= n
		}
	}
	c.mu.Unlock()

	buf, err := c.Repository.LoadUnpacked(ctx, restic.IndexFile, id)
	if err != nil {
		return nil, err
	}
	idx, err := index.DecodeIndex(buf, id)
	if err != nil {
		return nil, err
	}
	if ctx.Err() == nil && c.store(id, idx) {
		c.discardRaw(id)
	}
	return idx, nil
}

// Remove only a redundant local raw object. This must never call the
// backend's Remove or consume the corruption-retry budget of Cache.Forget.
func (c *backupIndexLoader) discardRaw(id restic.ID) {
	if c.raw == nil {
		return
	}
	name := id.String()
	err := c.raw.Remove(filepath.Join(name[:2], name))
	if err != nil && !os.IsNotExist(err) {
		c.mu.Lock()
		c.stats.Warning = err
		c.mu.Unlock()
	}
}

func (c *backupIndexLoader) store(id restic.ID, idx *index.Index) bool {
	c.mu.Lock()
	remaining := c.limit - c.stats.Bytes
	c.mu.Unlock()
	if remaining < indexCacheOverhead+12 {
		return false
	}
	n := c.aead.NonceSize()
	buf := idx.AppendCache(make([]byte, n), id)
	if buf == nil || int64(len(buf)+c.aead.Overhead()) > remaining {
		return false
	}
	rand.Read(buf[:n])
	raw := c.aead.Seal(buf[:n], buf[:n], buf[n:], id[:])
	c.mu.Lock()
	defer c.mu.Unlock()
	if int64(len(raw)) > c.limit-c.stats.Bytes || c.sizes[id] != 0 {
		return false
	}
	if err := c.publish(id, raw); err != nil {
		c.stats.Warning = err
		c.limit = 0
		return false
	}
	c.sizes[id] = int64(len(raw))
	c.stats.Bytes += int64(len(raw))
	c.stats.Stored++
	return true
}

// A single writer and one private temporary file bound the disk usage,
// including an interrupted write. A crash can only lose cache hits.
func (c *backupIndexLoader) publish(id restic.ID, raw []byte) error {
	f, err := c.dir.OpenFile(indexCacheTemp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer c.dir.Remove(indexCacheTemp)
	_, err = f.Write(raw)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return c.dir.Rename(indexCacheTemp, id.String()+".bin")
}
