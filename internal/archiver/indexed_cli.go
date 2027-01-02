package archiver

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path"
	"strings"

	"github.com/restic/restic/internal/apfs"
	"github.com/restic/restic/internal/fs"
	"github.com/restic/restic/internal/restic"
	bolt "go.etcd.io/bbolt"
)

const MaxIndexedFork = 1 << 20
const forkReceiptSize = 1 + 8 + 32

type IndexedPolicy struct {
	AccessMatch func(string, uint64, int64) bool
	RefreshWatch bool
	Static      SelectByNameFunc
	Markers     []string
	AttributesMatch func(string, uint64, [32]byte) bool
	ForkMatches func(string, uint64, [32]byte) bool
}

func validWatch(v []byte) bool {
	return len(v) == 1 && v[0] == 1 ||
		len(v) == forkReceiptSize && (v[0] == 2 || v[0] == 3) && binary.BigEndian.Uint64(v[1:9]) != 0
}

func (p *indexedPass) watchExcluded(name string) error {
	if !indexedName(p.root, name) {
		return errors.New("invalid exclusion watch")
	}
	return p.put(watchesBucket, []byte(name), []byte{1})
}

// The marker can be omitted by another pattern or modified through an
// unselected alias. Even a nonmatching header can start matching later.
// Lookup on the source filesystem respects its case and Unicode rules.
func (p *indexedPass) checkMarkers(source fs.FS, name, dir string) error {
	for _, spec := range p.policy.Markers {
		base, header, _ := strings.Cut(spec, ":")
		if base == "" || base == "." || base == ".." || path.Base(base) != base {
			return errors.New("indexed marker must be a basename")
		}
		fi, err := source.Lstat(source.Join(dir, base))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if header != "" && !fi.Mode.IsRegular() {
			return errors.New("indexed marker with header must be a regular file")
		}
		p.blockedDirs[name] = true
	}
	if p.blockedDirs[name] {
		return p.watchExcluded(name)
	}
	return nil
}

// IndexedSession owns the current scratch transaction, including any batch
// rollovers. Installation of the encrypted image is the caller's final step.
type IndexedSession struct {
	p    *indexedPass
	tree restic.ID
}

func (s *IndexedSession) PublishedTree() restic.ID { return s.tree }

func (s *IndexedSession) Close() {
	if s != nil && s.p.tx != nil {
		_ = s.p.tx.Rollback()
		s.p.tx = nil
	}
}

func PrepareIndexedSession(ctx context.Context, db *bolt.DB, root string, opts SnapshotOptions, delta *apfs.ReplicationChanges, policy IndexedPolicy) (*IndexedSession, error) {
	if policy.Static == nil || opts.ValidateSource == nil {
		return nil, errors.New("missing source or policy")
	}
	tx, err := db.Begin(true)
	if err != nil {
		return nil, err
	}
	parent := opts.ParentSnapshot
	if delta == nil {
		parent = nil
	}
	p, err := prepareWithPolicy(ctx, tx, root, parent, delta, &policy)
	if err != nil {
		_ = tx.Rollback()
		return nil, err
	}
	if delta == nil && opts.ParentSnapshot != nil {
		p.parent, p.rebuilding = opts.ParentSnapshot, true
	}
	s := &IndexedSession{p: p}
	if err := p.checkIndexedPlan(ctx); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

func (s *IndexedSession) Stats() string {
	p := s.p
	return fmt.Sprintf("dirs=%d files=%d reused_dirs=%d reused_files=%d watches=%d fork_matches=%d postings=%d attr_matches=%d watch_data_reused=%d watch_bytes=%d access_reused=%d access_bytes=%d",
		p.directories, p.files, p.reusedDirs, p.reusedFiles, p.watches, len(p.checkedForks)-p.attributeMatches, p.postings, p.attributeMatches, p.watchReused, p.watchBytes, p.accessReused, p.accessBytes)
}

func (s *IndexedSession) Archive(ctx context.Context, a *Archiver, targets []string, opts SnapshotOptions) (restic.ID, *Summary, error) {
	p := s.p
	if p.tx == nil || a.Options.indexed != nil {
		return restic.ID{}, nil, errors.New("invalid indexed session")
	}
	a.Options.indexed = p
	defer func() { a.Options.indexed = nil }()
	sn, id, summary, err := a.Snapshot(ctx, targets, opts)
	if err != nil {
		return id, nil, err
	}
	if p.parent != nil {
		id, err = p.publishExperiment(ctx, a.Repo, sn, opts.ValidateSource)
		if err != nil {
			return id, nil, err
		}
	}
	s.tree = *sn.Tree
	tx := p.tx
	p.tx = nil
	return id, summary, tx.Commit()
}
