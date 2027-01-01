package archiver

import (
	"crypto/sha256"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"path"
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
	if p.policy != nil && p.policy.Hybrid != nil {
		aliases := p.tx.Bucket(aliasesBucket)
		if aliases == nil {
			return errors.New("missing hybrid hard-link index")
		}
		if err := aliases.ForEach(func(k, v []byte) error {
			if len(v) != 1 || v[0] != 1 || !p.marked[string(k)] {
				return errors.New("uncovered hybrid hard link")
			}
			return ctx.Err()
		}); err != nil {
			return err
		}
	}
	seen := 0
	if err := watches.ForEach(func(k, v []byte) error {
		digest, checked := p.checkedForks[string(k)]
		if !validWatch(v) || (!p.marked[string(k)] && (!checked || len(v) != forkReceiptSize || digest != sha256.Sum256(v))) {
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
