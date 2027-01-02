package apfs

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"slices"
	"sort"
)

// ReplicationChanges is a positive veto only. IDs in APFS extent operations
// identify streams, not necessarily inodes. Keep the two domains conservative:
// a collision may force an unnecessary read but never permits reuse.
type ReplicationChanges struct {
	ids                    []uint64
	checked                receiptSet
	catalog                *indexedCatalog
	Bytes, Payload, Ranges uint64
}

func (p *ReplicationChanges) Contains(id uint64) bool {
	if id == 0 || p == nil {
		return true
	}
	_, ok := slices.BinarySearch(p.ids, id)
	return ok
}

func (p *ReplicationChanges) Count() int { return len(p.ids) }

const maxReplicationIDs = 8 << 20

func (p *ReplicationChanges) add(id uint64) error {
	if id == 0 {
		return errors.New("zero APFS record ID")
	}
	if len(p.ids) > 0 && p.ids[len(p.ids)-1] == id {
		return nil
	}
	if len(p.ids) >= maxReplicationIDs {
		return errors.New("replication ID budget exceeded")
	}
	p.ids = append(p.ids, id)
	return nil
}

func (p *ReplicationChanges) compact() {
	sort.Slice(p.ids, func(i, j int) bool { return p.ids[i] < p.ids[j] })
	p.ids = slices.Compact(p.ids)
}

// A bounded decoder. Read the payload once for CRC, never store or log it.
// The caller must also verify the pinned pair before and after the read.
func decodeReplication(ctx context.Context, r io.Reader, a, b [16]byte) (*ReplicationChanges, error) {
	if a == b || a == [16]byte{} || b == [16]byte{} {
		return nil, errors.New("invalid endpoint UUIDs")
	}
	p := new(ReplicationChanges)
	if ctx.Value(receiptKey{}) != nil {
		p.checked = make(receiptSet)
		p.catalog = new(indexedCatalog)
	}
	table := crc32.MakeTable(crc32.Castagnoli)
	var crc uint32
	buf := make([]byte, (1<<20)+1024)
	le := binary.LittleEndian
	read := func(off, n int) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if off+n > len(buf) || n < 0 || p.Bytes+uint64(n) > 128<<30 {
			return errors.New("oversized replication input")
		}
		if _, err := io.ReadFull(r, buf[off:off+n]); err != nil {
			return err
		}
		p.Bytes += uint64(n)
		return nil
	}
	if err := read(0, 1024); err != nil {
		return nil, err
	}
	if buf[0] != 5 || le.Uint32(buf[1:]) != 0x3b7c312c || [16]byte(buf[25:]) != a || [16]byte(buf[41:]) != b {
		return nil, errors.New("wrong replication header")
	}
	crc = crc32.Update(crc, table, buf[:1024])
	for {
		if err := read(0, 1); err != nil {
			return nil, err
		}
		op := buf[0]
		var n int
		switch op {
		case 2:
			n = 18
		case 6:
			n = 141
		case 7:
			n = 5
		case 8:
			n = 3
		case 9:
			n = 21
		case 10, 12:
			n = 25
		default:
			return nil, fmt.Errorf("unsupported replication opcode %d", op)
		}
		if err := read(1, n-1); err != nil {
			return nil, err
		}
		switch op {
		case 6:
			crc = crc32.Update(crc, table, buf[:137])
			if le.Uint64(buf[129:]) != p.Bytes || le.Uint32(buf[137:]) != crc {
				return nil, errors.New("bad replication length or CRC32C")
			}
			if k, e := r.Read(buf[:1]); k != 0 || e != io.EOF {
				return nil, errors.New("replication trailing data or read error")
			}
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			p.compact()
			return p, nil
		case 7, 8:
			k, v := int(le.Uint16(buf[1:])), 0
			if op == 7 {
				v = int(le.Uint16(buf[3:]))
			}
			if k < 8 || v > 3808 {
				return nil, errors.New("bad replication key/value length")
			}
			if err := read(n, k+v); err != nil {
				return nil, err
			}
			key := le.Uint64(buf[n:])
			kind, id := key>>60, key&((1<<60)-1)
			if err := p.add(id); err != nil {
				return nil, err
			}
			switch kind {
			case 3:
				if op == 7 {
					if v < 16 {
						return nil, errors.New("short inode")
					}
					sid := le.Uint64(buf[n+k+8:])
					if sid != 0 {
						if err := p.add(sid); err != nil {
							return nil, err
						}
					}
				}
			case 9:
				if op == 7 {
					if v < 8 {
						return nil, errors.New("short directory record")
					}
					if err := p.add(le.Uint64(buf[n+k:])); err != nil {
						return nil, err
					}
				}
			case 4, 5, 6, 7, 8, 10, 11, 12, 13:
			default:
				return nil, fmt.Errorf("unknown replication key %d", kind)
			}
			n += k + v
		case 9, 10, 12:
			sid, off := le.Uint64(buf[1:]), le.Uint64(buf[9:])
			if err := p.add(sid); err != nil {
				return nil, err
			}
			length := le.Uint64(buf[17:])
			if op == 9 {
				length = uint64(le.Uint32(buf[17:]))
				if length > 1<<20 {
					return nil, errors.New("oversized write")
				}
				if err := read(n, int(length)); err != nil {
					return nil, err
				}
				n += int(length)
				p.Payload += length
			}
			if length == 0 || length > 1<<63 || off > 1<<63-length {
				return nil, errors.New("invalid stream range")
			}
			p.Ranges++
		}
		if p.checked != nil {
			if err := p.catalog.observe(buf[:n]); err != nil {
				return nil, err
			}
			p.catalog.noteAccessRecord(buf[:n])
			if err := p.checked.observe(buf[:n]); err != nil {
				return nil, err
			}
		}
		crc = crc32.Update(crc, table, buf[:n])
	}
}