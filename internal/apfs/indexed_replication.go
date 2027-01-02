package apfs

import (
	"context"
	"encoding/binary"
	"errors"
)

// Request an independent projection at the framing boundary. This checks
// decoder coverage, not whether the producer emitted every required record.
type receiptKey struct{}
type receiptSet map[uint64]struct{}

func WithIndexedReceipts(ctx context.Context) context.Context {
	return context.WithValue(ctx, receiptKey{}, true)
}

func (s receiptSet) observe(r []byte) error {
	le := binary.LittleEndian
	add := func(id uint64) {
		if id != 0 {
			s[id] = struct{}{}
		}
	}
	switch r[0] {
	case 9, 10, 12:
		add(le.Uint64(r[1:]))
	case 7, 8:
		start := 3
		if r[0] == 7 {
			start = 5
		}
		key := le.Uint64(r[start:])
		add(key & 0x0fffffffffffffff)
		if start == 5 {
			v := r[start+int(le.Uint16(r[1:])):]
			switch key >> 60 {
			case 3:
				add(le.Uint64(v[8:]))
			case 9:
				add(le.Uint64(v))
			}
		}
	}
	if len(s) > 1<<20 {
		return errors.New("indexed receipt budget exceeded")
	}
	return nil
}

// VisitIndexedIDs never hands a mutable ID slice to the consumer. Only
// projections from the same complete, CRC-checked decode may be used.
func (p *ReplicationChanges) VisitIndexedIDs(visit func(uint64) error) error {
	if p == nil || p.checked == nil || len(p.checked) != len(p.ids) {
		return errors.New("missing or inconsistent replication receipts")
	}
	for i, id := range p.ids {
		if i > 0 && p.ids[i-1] >= id {
			return errors.New("noncanonical replication IDs")
		}
		if _, ok := p.checked[id]; !ok || id == 0 {
			return errors.New("unaccounted replication ID")
		}
		if err := visit(id); err != nil {
			return err
		}
	}
	return nil
}
