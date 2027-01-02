package archiver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"path"

	bolt "go.etcd.io/bbolt"
)

// checkIndexedPlan runs on the authenticated working copy before starting
// any upload. Do not derive its obligations from the marked set. Check that
// set against the original receipts and postings, including every alias.
// This checks the consumer. It cannot infer operations absent from the stream.
func (p *indexedPass) checkIndexedPlan(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if p.tx == nil || !p.tx.Writable() || p.tx.DB() == nil || !p.marked[p.root] {
		return errors.New("invalid indexed traversal state")
	}
	if p.parent == nil || p.rebuilding {
		if p.delta != nil {
			return errors.New("unexpected delta during full pass")
		}
		return nil
	}
	if p.delta == nil || p.parent.ID() == nil || p.parent.Tree == nil ||
		*p.parent.ID() != p.baseID || *p.parent.Tree != p.baseTree {
		return errors.New("indexed parent changed after planning")
	}
	// Every required leaf must be reachable. Checking the immediate
	// parent of every element also catches missing interior ancestors.
	for name, marked := range p.marked {
		if !marked || !indexedName(p.root, name) || (name != p.root && !p.marked[path.Dir(name)]) {
			return errors.New("incomplete indexed ancestry")
		}
	}
	rows, watches := p.tx.Bucket(postingsBucket), p.tx.Bucket(watchesBucket)
	if rows == nil || watches == nil {
		return errors.New("missing indexed obligations")
	}
	hits := 0
	check := func(id uint64, component string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if id == 0 {
			return errors.New("zero indexed obligation")
		}
		c := rows.Cursor()
		prefix := binary.BigEndian.AppendUint64(nil, id)
		for k, v := c.Seek(prefix); bytes.HasPrefix(k, prefix); k, v = c.Next() {
			if len(k) <= 8 || !validIndexedValue(v) {
				return errors.New("invalid indexed obligation")
			}
			name := string(k[8:])
			if component != "" {
				if v[0] != 2 {
					continue
				}
				name += "/" + component
			}
			if !p.marked[name] {
				return errors.New("missing indexed alias or component")
			}
			hits++
		}
		return ctx.Err()
	}
	if err := p.delta.VisitIndexedIDs(func(id uint64) error { return check(id, "") }); err != nil {
		return err
	}
	if err := p.delta.VisitIndexedNames(check); err != nil {
		return err
	}
	if hits != p.planHits {
		return errors.New("indexed postings changed during planning")
	}
	return p.checkWatchCoverage(ctx, watches)
}

func (p *indexedPass) checkWatchCoverage(ctx context.Context, watches *bolt.Bucket) error {
	seen := 0
	if err := watches.ForEach(func(k, v []byte) error {
		name := string(k)
		if !indexedName(p.root, name) || !validWatch(v) {
			return errors.New("invalid indexed watch")
		}
		if digest, checked := p.checkedForks[name]; checked {
			if len(v) != forkReceiptSize || digest != sha256.Sum256(v) {
				return errors.New("changed indexed fork receipt")
			}
		} else if !p.marked[name] && (!p.marked[path.Dir(name)] || !p.watchVeto(name)) {
			return errors.New("uncovered indexed watch")
		}
		seen++
		return ctx.Err()
	}); err != nil {
		return err
	}
	if seen != p.watches {
		return errors.New("indexed watches changed during planning")
	}
	return nil
}
