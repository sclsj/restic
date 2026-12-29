package apfs

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"slices"
	"testing"
	"testing/iotest"
)

// All negative cases have correct outer lengths and checksums.
func TestIndexedRecordContract(t *testing.T) {
	le := binary.LittleEndian
	item := func(kind, id uint64, tail, value []byte) []byte {
		key := append(le.AppendUint64(nil, kind<<60|id), tail...)
		op := le.AppendUint16([]byte{8}, uint16(len(key)))
		if value != nil {
			op[0] = 7
			op = le.AppendUint16(op, uint16(len(value)))
		}
		return append(append(op, key...), value...)
	}
	parse := func(records ...[]byte) (*ReplicationChanges, error) {
		raw, a, b := streamExample()
		body := bytes.Clone(raw[:1024])
		for _, record := range records {
			body = append(body, record...)
		}
		body = append(body, raw[len(raw)-141:]...)
		le.PutUint64(body[len(body)-12:], uint64(len(body)))
		le.PutUint32(body[len(body)-4:], crc32.Checksum(body[:len(body)-4], crc32.MakeTable(crc32.Castagnoli)))
		return decodeReplication(WithIndexedReceipts(t.Context()), iotest.OneByteReader(bytes.NewReader(body)), a, b)
	}
	name := func(s string) []byte { return append(le.AppendUint32(nil, uint32(len(s)+1)), []byte(s+"\x00")...) }
	number := func(i uint64) []byte { return le.AppendUint64(nil, i) }
	reg := func(sid uint64) []byte {
		v := make([]byte, 92)
		le.PutUint64(v[8:], sid)
		le.PutUint16(v[80:], 0100644)
		return item(3, 48, nil, v)
	}
	dir := append(number(48), make([]byte, 10)...)
	sibling := append(le.AppendUint16(number(99), 2), 'b', 0)
	got, err := parse(reg(42), item(9, 99, name("a"), nil), item(9, 99, name("A"), dir),
		item(5, 48, number(57), sibling), item(12, 58, nil, number(61)))
	if err != nil { t.Fatal(err) }
	if got.CheckIndexedStream(48, 42) != nil || got.CheckIndexedStream(48, 48) == nil { t.Fatal("owner") }
	var names []string
	err = got.VisitIndexedNames(func(id uint64, name string) error {
		if name == "" && id != 61 || name != "" && id != 99 { t.Fatal(id, name) }
		names = append(names, name)
		return nil
	})
	slices.Sort(names)
	if err != nil || !slices.Equal(names, []string{"", "A", "a", "b"}) { t.Fatal(names, err) }
	for i, bad := range [][]byte{
		append([]byte{2}, make([]byte, 17)...), item(3, 42, nil, make([]byte, 16)), reg(0), reg(43),
		item(4, 22, []byte{2,0,'a',0}, []byte{1,0,0,0}), item(4, 22, []byte{2,0,'a',0}, []byte{2,0,1,0}),
		item(5, 42, number(65), sibling[:11]), item(6, 13, nil, []byte{}),
		item(9, 99, name("../x"), dir), item(9, 99, name("."), dir), item(9, 99, name("x\x00"), nil),
		item(9, 99, name("ab")[:6], nil), item(9, 99, name("q"), number(1)),
		item(12, 57, nil, number(0)), item(13, 57, nil, nil),
	} {
		if v, err := parse(reg(42), bad); v != nil || err == nil { t.Fatalf("accepted record %d", i) }
	}
}
