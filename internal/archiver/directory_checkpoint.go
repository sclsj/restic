package archiver

import (
	"context"
	"path/filepath"
	"sync/atomic"

	"github.com/restic/restic/internal/data"
	"github.com/restic/restic/internal/restic"
)

// Stop consolidating at a bounded frontier. Large parents retain their child
// checkpoints, so one missing pack cannot invalidate the entire volume.
const maxDirectoryRefs = 4096

type persistedIndex interface {
	LookupPersistedBlobSize(restic.BlobHandle) (uint, bool)
}

type directoryBuilder struct {
	d            *directoryStore
	errors       *atomic.Uint64
	startErrors  uint64
	repo         restic.Loader
	path, source string
	inode        uint64
	summary      subtreeSummary
	children     []string
}

func (j *ResumeJournal) boundStore(device uint64) *directoryStore {
	if j == nil {
		return nil
	}
	j.mu.RLock()
	defer j.mu.RUnlock()
	if device == 0 || device != j.snapshotDevice || j.stateLock == nil || j.activeSnapshotName != j.Header.APFSSnapshotName || j.activeSnapshotUUID != j.Header.APFSSnapshotUUID {
		return nil
	}
	return j.directories
}

func (d *directoryStore) summaryBytes(path, source string, inode uint64) []byte {
	d.mu.Lock()
	defer d.mu.Unlock()
	r := d.lookup(path, source)
	if r == nil || r.inode != inode {
		return nil
	}
	return r.summary
}

func (d *directoryStore) summaryFor(path, source string, inode uint64) (subtreeSummary, bool) {
	var s subtreeSummary
	ok := s.decode(d.summaryBytes(path, source, inode))
	return s, ok
}

func (d *directoryStore) reusable(ctx context.Context, repo persistedIndex, path, source string, inode uint64) (subtreeSummary, bool) {
	return d.reusableWithCache(ctx, repo, path, source, inode, nil)
}

// A tree callback can precede both pack upload and index publication.
// Only persisted references may authorize reuse, even on a cache miss.
func (d *directoryStore) reusableWithCache(ctx context.Context, repo persistedIndex, path, source string, inode uint64, cache *ReferenceCache) (subtreeSummary, bool) {
	if !d.resumed || inode == 0 {
		return subtreeSummary{}, false
	}
	raw := d.summaryBytes(path, source, inode)
	var s subtreeSummary
	if !s.decode(raw) || s.Tree.IsNull() || len(s.Refs) > maxDirectoryRefs {
		return subtreeSummary{}, false
	}
	root := s.Refs[len(s.Refs)-1].Handle
	if root.Type != restic.TreeBlob || root.ID != s.Tree || !cache.verify(ctx, repo, raw, &s) {
		return subtreeSummary{}, false
	}
	return s, true
}

// add is called in tree order, after all workers producing this child have
// finished. Never keep the whole volume's reference list in memory.
func (b *directoryBuilder) add(path string, n *data.Node) bool {
	if n == nil || n.Error != "" || len(b.children) >= maxDirectoryRefs {
		return false
	}
	s := &b.summary
	switch n.Type {
	case data.NodeTypeFile:
		if n.Links != 1 || len(n.Content) >= maxDirectoryRefs-len(s.Refs) || ^uint64(0)-s.Bytes < n.Size {
			return false
		}
		// Legacy sparse representations need their layout verifier on each reuse.
		if _, legacy := n.GenericAttributes[data.TypeDarwinSparseExtents]; legacy {
			return false
		}
		var size uint64
		for _, id := range n.Content {
			h := restic.BlobHandle{Type: restic.DataBlob, ID: id}
			length, ok := b.repo.LookupBlobSize(h)
			if !ok || id.IsNull() || uint64(length) > n.Size-size {
				return false
			}
			size += uint64(length)
			s.Refs = append(s.Refs, subtreeRef{Handle: h, Size: length})
		}
		if size != n.Size {
			return false
		}
		s.Files++
		s.Bytes += size
	case data.NodeTypeDir:
		if n.Subtree == nil {
			return false
		}
		child, ok := b.d.summaryFor(path, filepath.Join(b.source, n.Name), n.Inode)
		if !ok || child.Tree != *n.Subtree || len(child.Refs) >= maxDirectoryRefs-len(s.Refs) || ^uint64(0)-s.Bytes < child.Bytes {
			return false
		}
		s.Refs = append(s.Refs, child.Refs...)
		s.Files += child.Files
		s.Dirs += 1 + child.Dirs
		s.Bytes += child.Bytes
	default:
		// Non-file nodes are fully represented by the authenticated tree.
		return len(n.Content) == 0 && n.Subtree == nil
	}
	b.children = append(b.children, path)
	return true
}

func (b *directoryBuilder) finish(tree restic.ID, length uint) error {
	if tree.IsNull() || b.inode == 0 || length == 0 {
		return nil
	}
	s := &b.summary
	s.Version = subtreeSummaryVersion
	s.Tree = tree
	s.Refs = append(s.Refs, subtreeRef{Handle: restic.BlobHandle{Type: restic.TreeBlob, ID: tree}, Size: length})
	raw := s.encode()
	if raw == nil {
		return nil
	}
	d := b.d
	// Seed only substantial, fully observed groups. Reusing this compact
	// list later still requires event coverage and a fresh index check.
	// Never promote a resumed journal or cache one entry per tiny leaf.
	if !d.resumed && len(s.Refs) >= 1024 {
		if cache, ok := b.repo.(subtreeSummaryCache); ok && cache.BackupSubtreeSummaryEnabled() {
			cache.StoreBackupSubtreeSummary(tree, raw)
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.failure != nil {
		return d.failure
	}
	for _, child := range b.children {
		if !d.resumed && d.pending[child] != nil {
			delete(d.pending, child)
		} else {
			d.pending[child] = nil
		}
	}
	d.pending[b.path] = &checkpointRecord{source: b.source, inode: b.inode, summary: raw}
	d.bytes += len(b.path) + len(b.source) + len(raw)
	return d.maybeFlush()
}
