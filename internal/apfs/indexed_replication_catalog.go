package apfs

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"unicode/utf8"
)

// This is the indexed selector's supported subset, not a general receiver.
// Payload is consumed by the framing/CRC reader. All selected changes are
// subsequently read through the pinned logical filesystem.
type indexedCatalog struct {
	access map[uint64]bool
	names map[uint64][]string
	owners map[uint64]uint64
	backlinks map[uint64]struct{}
	items, nameBytes int
}

func catalogName(raw []byte, length int, component bool) bool {
	if length < 2 || len(raw) != length || raw[length-1] != 0 {
		return false
	}
	name := raw[:length-1]
	return !bytes.ContainsRune(name, 0) && utf8.Valid(name) &&
		(!component || (bytes.IndexByte(name, '/') < 0 && string(name) != "." && string(name) != ".."))
}

func (c *indexedCatalog) note(parent uint64, name []byte) error {
	if parent == 0 || c.items >= 1<<20 || c.nameBytes + len(name) > 64<<20 {
		return errors.New("invalid or oversized replication namespace")
	}
	if c.names == nil {
		c.names = make(map[uint64][]string)
	}
	c.items++
	c.nameBytes += len(name)
	c.names[parent] = append(c.names[parent], string(name[:len(name)-1]))
	return nil
}

// The caller already checked all enclosing lengths. Reject any unfamiliar
// shape, including keys that only the older positive-veto reader accepts.
func (c *indexedCatalog) observe(r []byte) error {
	le := binary.LittleEndian
	switch r[0] {
	case 2:
		// Packed document-ID association. A swap can move the association
		// without moving the name. Never treat a document ID as an inode.
		if len(r) != 18 || le.Uint32(r[1:]) != 18 || r[5] > 1 || le.Uint32(r[6:]) == 0 {
			return errors.New("invalid replication document record")
		}
		owner := le.Uint64(r[10:])
		if (r[5] == 1) != (owner == 0) || owner >= 1<<60 {
			return errors.New("invalid replication document owner")
		}
		if owner != 0 {
			return c.link(owner)
		}
		// All old tracked owners are unconditional watches.
		return nil
	case 9, 10, 12:
		return nil
	case 7, 8:
	default:
		return fmt.Errorf("unsupported indexed replication operation %d", r[0])
	}
	set := r[0] == 7
	start := 3
	if set {
		start = 5
	}
	end := start + int(le.Uint16(r[1:]))
	header := le.Uint64(r[start:])
	kind, id := header >> 60, header & ((1<<60)-1)
	k, v := r[start+8:end], r[end:]
	invalid := func() error {
		return fmt.Errorf("unsupported indexed catalog record op=%d kind=%d key=%d value=%d", r[0], kind, len(k)+8, len(v))
	}
	switch kind {
	case 3: // inode, packed fixed prefix followed by extended fields
		if len(k) != 0 || (set && len(v) < 92) {
			return invalid()
		}
		if set && le.Uint16(v[80:])&0170000 == 0100000 {
			sid := le.Uint64(v[8:])
			if sid == 0 || len(c.owners) >= 1<<20 {
				return invalid()
			}
			if c.owners == nil {
				c.owners = make(map[uint64]uint64)
			}
			if old, ok := c.owners[id]; ok && old != sid {
				return errors.New("ambiguous regular file stream")
			}
			c.owners[id] = sid
		}
	case 4: // named attribute. Existing detached storage is watched.
		if len(k) < 2 || !catalogName(k[2:], int(le.Uint16(k)), false) {
			return invalid()
		}
		if set {
			if len(v) < 4 {
				return invalid()
			}
			flags := le.Uint16(v)
			// 0x11 was observed on both hosted builds. Its extra flag is
			// opaque. Only admit this external shape. Never decode its data.
			if flags & ^uint16(0xf) != 0 && flags != 0x11 {
				return invalid()
			}
			switch flags & 3 {
			case 1:
				if len(v) != 52 || le.Uint16(v[2:]) != 48 || le.Uint64(v[4:]) == 0 {
					return invalid()
				}
			case 2:
				if int(le.Uint16(v[2:])) != len(v)-4 {
					return invalid()
				}
			default:
				return invalid()
			}
		}
	case 5: // sibling name changes may arrive without a new sibling map
		if len(k) != 8 || le.Uint64(k) == 0 {
			return invalid()
		}
		if set {
			if len(v) < 10 || !catalogName(v[10:], int(le.Uint16(v[8:])), true) {
				return invalid()
			}
			return c.note(le.Uint64(v), v[10:])
		}
	case 6: // data stream reference count
		if len(k) != 0 || (set && len(v) != 4) {
			return invalid()
		}
	case 9: // hashed directory record, preserve the exact component bytes
		if len(k) < 4 || !catalogName(k[4:], int(le.Uint32(k)&1023), true) || (set && len(v) < 18) {
			return invalid()
		}
		return c.note(id, k[4:])
	case 10: // APFS_TYPE_DIR_STATS, Apple File System Reference pp. 80-81
		// The framing reader already invalidates the key ID. The four
		// uint64 fields are accounting data, never a content receipt.
		if len(k) != 0 || (set && len(v) != 32) {
			return invalid()
		}
		if set {
			if parent := le.Uint64(v[16:]); parent != 0 {
				return c.link(parent)
			}
		}
	case 12: // sibling ID -> inode
		if len(k) != 0 || (set && (len(v) != 8 || le.Uint64(v) == 0)) {
			return invalid()
		}
		if set {
			return c.link(le.Uint64(v))
		}
	default:
		return invalid()
	}
	return nil
}

func (c *indexedCatalog) link(id uint64) error {
	if id == 0 || id >= 1<<60 || len(c.backlinks) >= 1<<20 {
		return errors.New("invalid or oversized replication owner map")
	}
	if c.backlinks == nil {
		c.backlinks = make(map[uint64]struct{})
	}
	c.backlinks[id] = struct{}{}
	return nil
}

// VisitIndexedNames supplements the ID projection. A changed directory
// entry at an existing name invalidates that child directly, even if neither
// the previous object nor any of its old aliases acquired an inode update.
func (p *ReplicationChanges) VisitIndexedNames(visit func(uint64, string) error) error {
	if p == nil || p.catalog == nil || p.checked == nil {
		return errors.New("missing replication catalog")
	}
	for parent, names := range p.catalog.names {
		for _, name := range names {
			if err := visit(parent, name); err != nil {
				return err
			}
		}
	}
	for id := range p.catalog.backlinks {
		if err := visit(id, ""); err != nil {
			return err
		}
	}
	return nil
}

func (p *ReplicationChanges) CheckIndexedStream(ino, sid uint64) error {
	if p == nil || p.catalog == nil || sid == 0 || ino == 0 {
		return errors.New("missing indexed owner or stream")
	}
	if expected, ok := p.catalog.owners[ino]; ok && expected != sid {
		return errors.New("replication inode disagrees with frozen stream owner")
	}
	return nil
}
