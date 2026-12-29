package archiver

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/restic/restic/internal/apfs"
	"github.com/restic/restic/internal/data"
	"github.com/restic/restic/internal/fs"
	"github.com/restic/restic/internal/restic"
	bolt "go.etcd.io/bbolt"
)

// An indexedPass is single use and package private. The transaction belongs
// to an authenticated private working copy, never to the previous generation.
// A nil parent means build the initial index alongside a normal full backup.
// A non-nil parent always returns an UNPUBLISHED tree, even on a quiet delta.
type indexedPass struct {
	tx                                                                      *bolt.Tx
	parent                                                                  *data.Snapshot
	root                                                                    string
	marked                                                                  map[string]bool
	device                                                                  uint64
	started                                                                 bool
	directories, files, reusedDirs, reusedFiles, audited, watches, postings int
}

var postingsBucket = []byte("indexed-v1/postings")
var watchesBucket = []byte("indexed-v1/watch")
var streamsBucket = []byte("indexed-v1/streams")

func posting(id uint64, name string) []byte {
	return append(binary.BigEndian.AppendUint64(nil, id), name...)
}

func indexedName(root, name string) bool {
	return (name == root || strings.HasPrefix(name, root+"/")) && name == path.Clean(name)
}

func prepareIndexed(ctx context.Context, tx *bolt.Tx, root string, parent *data.Snapshot, delta *apfs.ReplicationChanges) (*indexedPass, error) {
	if tx == nil || !tx.Writable() || path.Dir(root) != "/" || root == "/" || path.Clean(root) != root {
		return nil, errors.New("invalid index context")
	}
	p := &indexedPass{tx: tx, root: root, parent: parent, marked: map[string]bool{root: true}}
	for _, b := range [][]byte{postingsBucket, watchesBucket, streamsBucket} {
		if parent == nil {
			if _, err := tx.CreateBucket(b); err != nil {
				return nil, err
			}
		} else if tx.Bucket(b) == nil {
			return nil, errors.New("missing mapping bucket")
		}
	}
	if parent == nil {
		if delta != nil {
			return nil, errors.New("unexpected seed delta")
		}
		return p, nil
	}
	if parent.ID() == nil || parent.Tree == nil || delta == nil {
		return nil, errors.New("missing indexed baseline")
	}
	mark := func(name string) error {
		if !indexedName(root, name) {
			return errors.New("invalid index path")
		}
		for ; name != "/" && !p.marked[name]; name = path.Dir(name) {
			if len(p.marked) >= 2000000 {
				return errors.New("indexed path limit")
			}
			p.marked[name] = true
		}
		return ctx.Err()
	}
	c := tx.Bucket(postingsBucket).Cursor()
	err := delta.VisitIndexedIDs(func(id uint64) error {
		key := binary.BigEndian.AppendUint64(nil, id)
		for k, v := c.Seek(key); k != nil && bytes.HasPrefix(k, key); k, v = c.Next() {
			if len(v) != 1 || v[0] < 1 || v[0] > 3 || len(k) <= 8 {
				return errors.New("malformed posting")
			}
			if err := mark(string(k[8:])); err != nil {
				return err
			}
		}
		return ctx.Err()
	})
	if err != nil {
		return nil, err
	}
	err = tx.Bucket(watchesBucket).ForEach(func(k, v []byte) error {
		if !bytes.Equal(v, []byte{1}) {
			return errors.New("invalid watch")
		}
		p.watches++
		return mark(string(k))
	})
	if err != nil {
		return nil, err
	}
	return p, nil
}

func (p *indexedPass) begin(o Options, targets []string, s SnapshotOptions) error {
	if p.started || s.ParentSnapshot != p.parent || len(targets) != 1 || "/"+path.Base(targets[0]) != p.root ||
		s.SkipIfUnchanged || s.ValidateSource == nil || !o.ForceReadFiles || o.ResumeJournal != nil ||
		o.NativeChanged != nil || o.FSEventsDirtyIndex != nil || o.ReplicationOwners != nil ||
		o.BootstrapParent || o.BootstrapInvalidations != nil || o.APFSCloneCache != nil {
		return errors.New("unsupported indexed pass or conflicting change signals")
	}
	p.started = true
	return nil
}

func (p *indexedPass) reuse(name string, n *data.Node) bool {
	if p.parent == nil || n == nil || p.marked[name] || !indexedName(p.root, name) {
		return false
	}
	if n.Type == data.NodeTypeDir {
		p.reusedDirs++
	} else {
		p.reusedFiles++
	}
	return true
}

// Only the synchronous dispatcher writes the transaction. Stale positive
// postings survive renames and deletions and can only increase traversal.
func (p *indexedPass) record(id uint64, name string, kind byte) error {
	if id == 0 || !indexedName(p.root, name) {
		return errors.New("invalid file identity or alias")
	}
	b := p.tx.Bucket(postingsBucket)
	k := posting(id, name)
	if old := b.Get(k); old != nil {
		if len(old) != 1 {
			return errors.New("invalid prior posting")
		}
		if old[0] == kind || kind == 3 {
			return nil
		}
		if old[0] != 3 {
			return errors.New("conflicting posting types")
		}
	}
	p.postings++
	return b.Put(k, []byte{kind})
}

func (p *indexedPass) observe(name string, fi *fs.ExtendedFileInfo, meta fs.File) error {
	if p.device == 0 {
		p.device = fi.DeviceID
	}
	if p.device == 0 || fi.DeviceID != p.device {
		return errors.New("indexed volume boundary")
	}
	tag := byte(1)
	if fi.Mode.IsDir() {
		tag = 2
		p.directories++
	}
	if err := p.record(fi.Inode, name, tag); err != nil {
		return err
	}
	if !fi.Mode.IsRegular() {
		return nil
	}
	p.files++
	reader, ok := meta.(interface{ ReplicationStream(uint64) uint64 })
	if !ok {
		return errors.New("stream identity unavailable")
	}
	sid := reader.ReplicationStream(fi.Inode)
	if err := p.record(sid, name, 1); err != nil {
		return err
	}
	return p.tx.Bucket(streamsBucket).Put([]byte(name), binary.BigEndian.AppendUint64(nil, sid))
}

// Validate changed repository trees, inheriting obligations only at the
// same path and same tree ID. No source lookup or oracle is used here.
// Hold a conservative watch on detached attributes and compressed files:
// the ordinary stat interface cannot reliably identify their data streams.
func (p *indexedPass) audit(ctx context.Context, r archiverRepo, previous, next *data.Snapshot) error {
	rows := p.tx.Bucket(postingsBucket)
	streams := p.tx.Bucket(streamsBucket)
	watch := p.tx.Bucket(watchesBucket)
	var visit func(string, restic.ID, restic.ID) error
	visit = func(prefix string, old, cur restic.ID) error {
		if old == cur {
			return nil
		}
		parents := map[string]restic.ID{}
		if !old.IsNull() {
			tree, err := data.LoadTree(ctx, r, old)
			if err != nil {
				return err
			}
			for entry := range tree {
				if entry.Error != nil {
					return entry.Error
				}
				if sub := entry.Node.Subtree; sub != nil {
					parents[entry.Node.Name] = *sub
				}
			}
		}
		tree, err := data.LoadTree(ctx, r, cur)
		if err != nil {
			return err
		}
		for entry := range tree {
			if entry.Error != nil {
				return entry.Error
			}
			n := entry.Node
			name := prefix + "/" + n.Name
			p.audited++
			kind := byte(1)
			if n.Subtree != nil {
				kind = 2
			}
			if n.Inode == 0 || !indexedName(p.root, name) || !bytes.Equal(rows.Get(posting(n.Inode, name)), []byte{kind}) {
				return fmt.Errorf("missing inode posting %q", name)
			}
			if n.Type == data.NodeTypeFile {
				sid := streams.Get([]byte(name))
				if len(sid) != 8 || binary.BigEndian.Uint64(sid) == 0 || !bytes.Equal(rows.Get(posting(binary.BigEndian.Uint64(sid), name)), []byte{1}) {
					return fmt.Errorf("missing stream posting %q", name)
				}
			}
			var md struct{ Flags *uint32 }
			raw := n.GenericAttributes[data.TypeDarwinFileMetadata]
			if json.Unmarshal(raw, &md) != nil || md.Flags == nil {
				return fmt.Errorf("missing Darwin metadata %q", name)
			}
			if len(n.ExtendedAttributes) > 0 || *md.Flags&0x20 != 0 {
				if err := watch.Put([]byte(name), []byte{1}); err != nil {
					return err
				}
			}
			if n.Subtree != nil {
				if err := visit(name, parents[n.Name], *n.Subtree); err != nil {
					return err
				}
			}
		}
		return ctx.Err()
	}
	var old restic.ID
	if previous != nil {
		old = *previous.Tree
	}
	return visit("", old, *next.Tree)
}
