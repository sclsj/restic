package apfs

import "encoding/binary"

// Eligibility is positive and deliberately narrow. Only a single catalog set for an ordinary inode owning its own stream can qualify. Other references to either identity veto it in either order.
func (c *indexedCatalog) noteAccessRecord(r []byte) {
	if c.access == nil {
		c.access = make(map[uint64]bool)
	}
	le := binary.LittleEndian
	switch r[0] {
	case 2:
		if id := le.Uint64(r[10:]); id != 0 {
			c.access[id] = false
		}
	case 9, 10, 12:
		c.access[le.Uint64(r[1:])] = false
	case 7, 8:
		start := 3
		if r[0] == 7 {
			start = 5
		}
		key := le.Uint64(r[start:])
		id, kind := key&((1<<60)-1), key>>60
		_, seen := c.access[id]
		c.access[id] = false
		if r[0] != 7 {
			return
		}
		v := r[start+int(le.Uint16(r[1:])):]
		switch kind {
		case 3:
			sid := le.Uint64(v[8:])
			if id == sid && !seen && c.owners[id] == id {
				c.access[id] = true
			} else if sid != 0 {
				c.access[sid] = false
			}
		case 9:
			c.access[le.Uint64(v)] = false
		}
	}
}

// An inode update can cover many operations. The caller must independently check both frozen endpoints, full dense maps and ordinary metadata before reusing content.
func (p *ReplicationChanges) SingleOwnerUpdate(id uint64) bool {
	if id == 0 || p == nil || p.checked == nil || p.catalog == nil || !p.catalog.access[id] || p.catalog.owners[id] != id {
		return false
	}
	_, linked := p.catalog.backlinks[id]
	return !linked && p.Contains(id)
}
