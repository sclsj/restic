package archiver

import (
	"bytes"
	"context"
	"errors"

	"github.com/restic/restic/internal/data"
	"github.com/restic/restic/internal/restic"
	bolt "go.etcd.io/bbolt"
)

// A failed generation is never repaired in place. Rebuild on a fresh image
// while preserving the restic parent. Do not inherit any nodes or audits.
func rebuildIndexed(ctx context.Context, tx *bolt.Tx, root string, parent *data.Snapshot) (*indexedPass, error) {
	if parent == nil || parent.ID() == nil || parent.Tree == nil {
		return nil, errors.New("missing repository parent for full index rebuild")
	}
	p, err := prepareIndexed(ctx, tx, root, nil, nil)
	if err != nil {
		return nil, err
	}
	p.parent, p.rebuilding = parent, true
	return p, nil
}

// Only the isolated research driver calls this after binding authenticated
// state to its pinned source pair. No API for unchecked CLI publication.
// A failed SaveSnapshot can have an indeterminate outcome. Never retry the
// same pass or install a mapping without first reloading the saved snapshot.
func (p *indexedPass) publishExperiment(ctx context.Context, repo archiverRepo, sn *data.Snapshot, validate func(context.Context) error) (restic.ID, error) {
	if p == nil || !p.started || p.published || p.parent == nil || p.parent.ID() == nil ||
		p.tx == nil || sn == nil || sn.ID() != nil || sn.Tree == nil || sn.Tree.IsNull() ||
		sn.Parent == nil || *sn.Parent != *p.parent.ID() || p.ranges != nil || validate == nil ||
		(p.delta == nil) != p.rebuilding {
		return restic.ID{}, errors.New("ineligible indexed publication")
	}
	if p.rebuilding && (p.reusedDirs != 0 || p.reusedFiles != 0) {
		return restic.ID{}, errors.New("reuse during forced rebase")
	}
	state := p.tx.Bucket(indexState)
	if state == nil || !bytes.Equal(state.Get([]byte("complete")), sn.Tree[:]) {
		return restic.ID{}, errors.New("uncommitted or wrong indexed tree")
	}
	if err := validate(ctx); err != nil {
		return restic.ID{}, err
	}
	if err := ctx.Err(); err != nil {
		return restic.ID{}, err
	}
	p.published = true
	return data.SaveSnapshot(ctx, repo, sn)
}
