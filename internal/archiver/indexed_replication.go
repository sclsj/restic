package archiver

import (
	"bytes"
	"context"
	"crypto/sha256"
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
	policy *IndexedPolicy
	blockedDirs map[string]bool
	checkedForks map[string][32]byte
	tx *bolt.Tx
	ranges *indexedRanges
	delta *apfs.ReplicationChanges
	parent *data.Snapshot
	root string
	marked map[string]bool
	device uint64
	baseID, baseTree restic.ID
	planHits int
	attributeMatches, watchReused int
	watchBytes, accessBytes uint64
	accessReused int
	nameMarks map[string]bool
	started, rebuilding, published bool
	directories, files, reusedDirs, reusedFiles, audited, watches, postings int
	batchWrites, batchBytes, flushes int
}

var postingsBucket = []byte("indexed-v2/postings")
var watchesBucket = []byte("indexed-v2/watch")
var indexState = []byte("indexed-v3/state")

func posting(id uint64, name string) []byte {
	return append(binary.BigEndian.AppendUint64(nil, id), name...)
}

func indexedName(root, name string) bool {
	return (name == root || strings.HasPrefix(name, root+"/")) && name == path.Clean(name)
}

func prepareIndexed(ctx context.Context, tx *bolt.Tx, root string, parent *data.Snapshot, delta *apfs.ReplicationChanges) (*indexedPass, error) {
	return prepareWithPolicy(ctx, tx, root, parent, delta, nil)
}

func prepareWithPolicy(ctx context.Context, tx *bolt.Tx, root string, parent *data.Snapshot, delta *apfs.ReplicationChanges, policy *IndexedPolicy) (*indexedPass, error) {
	if tx == nil || !tx.Writable() || !path.IsAbs(root) || (policy == nil && path.Dir(root) != "/") || root == "/" || path.Clean(root) != root {
		return nil, errors.New("invalid index context")
	}
	p := &indexedPass{policy: policy, blockedDirs: make(map[string]bool), checkedForks: make(map[string][32]byte), tx: tx, delta: delta, root: root, parent: parent, marked: map[string]bool{root: true}}
	for _, b := range [][]byte{postingsBucket, watchesBucket, indexState} {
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
	if !bytes.Equal(tx.Bucket(indexState).Get([]byte("complete")), parentTreeID(parent)) || parent.Tree == nil {
		return nil, errors.New("index not complete for parent")
	}
	if err := tx.Bucket(indexState).Delete([]byte("complete")); err != nil {
		return nil, err
	}
	if parent.ID() == nil || parent.Tree == nil || delta == nil {
		return nil, errors.New("missing indexed baseline")
	}
	p.baseID, p.baseTree = *parent.ID(), *parent.Tree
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
	lookup := func(id uint64, child string) error {
		if err := ctx.Err(); err != nil { return err }
		key := binary.BigEndian.AppendUint64(nil, id)
		for k, v := c.Seek(key); k != nil && bytes.HasPrefix(k, key); k, v = c.Next() {
			if !validIndexedValue(v) || len(k) <= 8 {
				return errors.New("malformed posting")
			}
			name := string(k[8:])
			if child != "" {
				if v[0] != 2 { continue }
				if child == "." || child == ".." || strings.ContainsAny(child, "/\x00") {
					return errors.New("invalid replication component")
				}
				name += "/" + child
				p.nameMarks[name] = true
			}
			p.planHits++
			if err := mark(name); err != nil {
				return err
			}
		}
		return ctx.Err()
	}
	p.nameMarks = make(map[string]bool)
	err := delta.VisitIndexedIDs(func(id uint64) error { return lookup(id, "") })
	if err == nil { err = delta.VisitIndexedNames(lookup) }
	if err != nil {
		return nil, err
	}
	if err := p.planWatches(ctx, mark); err != nil {
		return nil, err
	}
	return p, nil
}

// Watch leaves already have an exact disk index. Only their ancestors must
// be in memory to ensure the archiver reaches the parent listing. Stream
// and changed-name obligations always keep their direct marks.
func (p *indexedPass) planWatches(ctx context.Context, mark func(string) error) error {
	policy := p.policy
	return p.tx.Bucket(watchesBucket).ForEach(func(k, v []byte) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := string(k)
		if !indexedName(p.root, name) || !validWatch(v) {
			return errors.New("invalid watch")
		}
		p.watches++
		if len(v) == forkReceiptSize && !p.marked[name] && policy != nil && len(p.checkedForks) < 1000000 {
			check := policy.ForkMatches
			if v[0] == 3 {
				check = policy.AttributesMatch
			}
			if check != nil && check(name, binary.BigEndian.Uint64(v[1:9]), [32]byte(v[9:])) {
				p.checkedForks[name] = sha256.Sum256(v)
				if v[0] == 3 {
					p.attributeMatches++
				}
				return ctx.Err()
			}
		}
		if name == p.root {
			return mark(name)
		}
		return mark(path.Dir(name))
	})
}

// The working transaction can roll over during traversal. Resolve its
// current bucket on each lookup and never retain bbolt slices. Watch keys
// are never deleted during the pass. New watches can only veto more reuse.
func (p *indexedPass) watchVeto(name string) bool {
	if p.watches == 0 {
		return false
	}
	if p.tx == nil || p.tx.DB() == nil {
		return true
	}
	b := p.tx.Bucket(watchesBucket)
	if b == nil {
		return true
	}
	v := b.Get([]byte(name))
	digest, checked := p.checkedForks[name]
	if checked {
		return len(v) != forkReceiptSize || !validWatch(v) || digest != sha256.Sum256(v)
	}
	return v != nil
}

func (p *indexedPass) begin(o Options, targets []string, s SnapshotOptions) error {
	if p.started || s.ParentSnapshot != p.parent || len(targets) != 1 || (p.policy == nil && ("/"+path.Base(targets[0]) != p.root || len(s.Excludes) != 0)) ||
		(p.policy != nil && targets[0] != p.root) || s.SkipIfUnchanged || s.ValidateSource == nil || !o.ForceReadFiles || o.ResumeJournal != nil ||
		o.NativeChanged != nil || o.FSEventsDirtyIndex != nil || o.ReplicationOwners != nil ||
		(p.rebuilding && (p.delta != nil || p.ranges != nil)) ||
		o.BootstrapParent || o.BootstrapInvalidations != nil || o.APFSCloneCache != nil {
		return errors.New("unsupported indexed pass or conflicting change signals")
	}
	p.started = true
	return nil
}

func (p *indexedPass) reuse(name string, n *data.Node) bool {
	if p.rebuilding || p.parent == nil || n == nil || p.blockedDirs[path.Dir(name)] || p.marked[name] || !indexedName(p.root, name) || p.watchVeto(name) {
		return false
	}
	if n.Type == data.NodeTypeDir {
		p.reusedDirs++
	} else {
		p.reusedFiles++
	}
	return true
}

// A batch commit is only a scratch checkpoint. The authenticated parent
// remains immutable. Only the final successful audit writes "complete".
const (
	indexBatchWrites = 8192
	indexBatchBytes = 2 << 20
)

func parentTreeID(s *data.Snapshot) []byte {
	if s == nil || s.Tree == nil {
		return nil
	}
	return s.Tree[:]
}

func (p *indexedPass) put(bucket, k, v []byte) error {
	if p.tx == nil {
		return errors.New("closed indexed transaction")
	}
	if p.batchWrites >= indexBatchWrites || p.batchBytes+len(k)+len(v) > indexBatchBytes {
		tx := p.tx
		db := tx.DB()
		p.tx = nil
		if err := tx.Commit(); err != nil {
			return err
		}
		next, err := db.Begin(true)
		if err != nil {
			return err
		}
		p.tx = next
		p.batchWrites, p.batchBytes = 0, 0
		p.flushes++
	}
	p.batchWrites++
	p.batchBytes += len(k)+len(v)
	return p.tx.Bucket(bucket).Put(k, v)
}

// A regular inode posting contains its stream ID inline. A different
// stream also has a reverse posting. Older positive postings are retained.
func validIndexedValue(v []byte) bool {
	return len(v) == 1 && (v[0] == 1 || v[0] == 2) ||
		len(v) == 9 && v[0] == 1 && binary.BigEndian.Uint64(v[1:]) != 0
}

func (p *indexedPass) record(id uint64, name string, kind byte, sid uint64) error {
	if id == 0 || !indexedName(p.root, name) {
		return errors.New("invalid file identity or alias")
	}
	k := posting(id, name)
	v := []byte{kind}
	if sid != 0 {
		v = binary.BigEndian.AppendUint64(v, sid)
	}
	if !validIndexedValue(v) {
		return errors.New("invalid posting")
	}
	if old := p.tx.Bucket(postingsBucket).Get(k); old != nil {
		if !validIndexedValue(old) || old[0] != kind {
			return errors.New("invalid or conflicting posting")
		}
		if bytes.Equal(old, v) || sid == 0 {
			return nil
		}
	}
	p.postings++
	return p.put(postingsBucket,k,v)
}

func (p *indexedPass) regular(id uint64, name string, sid uint64) error {
	if sid == 0 {
		return errors.New("missing stream identity")
	}
	if err := p.record(id, name, 1, sid); err != nil {
		return err
	}
	if sid != id {
		return p.record(sid, name, 1, 0)
	}
	return nil
}

func (p *indexedPass) checkPosting(id uint64, name string, kind byte, regular bool) error {
	rows := p.tx.Bucket(postingsBucket)
	v := rows.Get(posting(id, name))
	if id == 0 || !indexedName(p.root, name) || !validIndexedValue(v) || v[0] != kind {
		return fmt.Errorf("missing inode posting %q", name)
	}
	if regular {
		if len(v) != 9 {
			return fmt.Errorf("missing stream association %q", name)
		}
		sid := binary.BigEndian.Uint64(v[1:])
		if sid != id {
			other := rows.Get(posting(sid, name))
			if !validIndexedValue(other) || other[0] != 1 {
				return fmt.Errorf("missing stream posting %q", name)
			}
		}
	}
	return nil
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
	if !fi.Mode.IsRegular() {
		return p.record(fi.Inode,name,tag,0)
	}
	p.files++
	reader, ok := meta.(interface{ ReplicationStream(uint64) uint64 })
	if !ok {
		return errors.New("stream identity unavailable")
	}
	sid := reader.ReplicationStream(fi.Inode)
	if p.parent != nil && !p.rebuilding {
		if err := p.delta.CheckIndexedStream(fi.Inode, sid); err != nil { return err }
	}
	return p.regular(fi.Inode, name, sid)
}

// Validate changed repository trees, inheriting obligations only at the
// same path and same tree ID. No source lookup or oracle is used here.
// Hold a conservative watch on detached attributes, compressed files and tracked documents:
// the ordinary stat interface cannot reliably identify their data streams.
func (p *indexedPass) audit(ctx context.Context, r archiverRepo, previous, next *data.Snapshot) error {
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
			if p.policy != nil && strings.HasPrefix(p.root, name+"/") && n.Subtree != nil {
				// The archiver regenerates structural ancestors on every pass.
				if err := visit(name, parents[n.Name], *n.Subtree); err != nil {
					return err
				}
				continue
			}
			p.audited++
			kind := byte(1)
			if n.Subtree != nil {
				kind = 2
			}
			if err := p.checkPosting(n.Inode, name, kind, n.Type == data.NodeTypeFile); err != nil {
				return err
			}
			var md struct{ Flags *uint32 }
			raw := n.GenericAttributes[data.TypeDarwinFileMetadata]
			if json.Unmarshal(raw, &md) != nil || md.Flags == nil {
				return fmt.Errorf("missing Darwin metadata %q", name)
			}
			if len(n.ExtendedAttributes) > 0 || *md.Flags&0x60 != 0 {
				watch := []byte{1}
				if p.policy != nil && n.Type == data.NodeTypeFile && *md.Flags&0x60 == 0 && len(n.ExtendedAttributes) == 1 {
					if fork := n.GetExtendedAttribute("com.apple.ResourceFork"); len(fork) > 0 && len(fork) <= MaxIndexedFork {
						digest := sha256.Sum256(fork)
						watch = append(binary.BigEndian.AppendUint64([]byte{2}, n.Inode), digest[:]...)
					}
				}
				if p.policy != nil && p.policy.AttributesMatch != nil && n.Type == data.NodeTypeFile && n.Links == 1 && n.Inode != 0 && n.Error == "" && *md.Flags == 0 {
					if digest, ok := WatchAttributeDigest(n.Size, n.ModTime, n.ChangeTime, n.UID, n.GID, n.ExtendedAttributes); ok {
						watch = append(binary.BigEndian.AppendUint64([]byte{3}, n.Inode), digest[:]...)
					}
				}
				if err := p.put(watchesBucket, []byte(name), watch); err != nil {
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
	if previous != nil && !p.rebuilding {
		old = *previous.Tree
	}
	if err := visit("", old, *next.Tree); err != nil {
		return err
	}
	return p.put(indexState, []byte("complete"), next.Tree[:])
}