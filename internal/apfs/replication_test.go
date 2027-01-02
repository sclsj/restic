package apfs

import (
	"bytes"
	"context"
	"encoding/binary"
	"hash/crc32"
	"os"
	"path/filepath"
	"testing"
	"testing/iotest"
)

func streamExample() ([]byte, [16]byte, [16]byte) {
	a, b := [16]byte{1}, [16]byte{2}
	data := make([]byte, 1024)
	data[0] = 5
	le := binary.LittleEndian
	le.PutUint32(data[1:], 0x3b7c312c)
	copy(data[25:], a[:])
	copy(data[41:], b[:])
	for _, op := range []byte{9, 10, 12} {
		item := make([]byte, 25)
		item[0] = op
		le.PutUint64(item[1:], 100+uint64(op))
		le.PutUint64(item[17:], 4)
		data = append(data, item...)
	}
	end := make([]byte, 141)
	end[0] = 6
	le.PutUint64(end[129:], uint64(len(data)+len(end)))
	data = append(data, end...)
	le.PutUint32(data[len(data)-4:], crc32.Checksum(data[:len(data)-4], crc32.MakeTable(crc32.Castagnoli)))
	return data, a, b
}

func TestReplicationFraming(t *testing.T) {
	raw, a, b := streamExample()
	ctx := t.Context()
	p, e := decodeReplication(ctx, iotest.OneByteReader(bytes.NewReader(raw)), a, b)
	if e != nil || p.Count() != 3 || p.Payload != 4 || !p.Contains(109) || !p.Contains(110) || !p.Contains(112) || p.Contains(111) {
		t.Fatal(p, e)
	}
	for _, off := range []int{0, 25, 41, 1024, 1045, len(raw) - 8, len(raw) - 1} {
		v := bytes.Clone(raw)
		v[off] ^= 255
		if p, e := decodeReplication(ctx, bytes.NewReader(v), a, b); p != nil || e == nil {
			t.Fatal("mutation accepted", off)
		}
	}
	for _, v := range [][]byte{raw[:1023], raw[:1046], raw[:len(raw)-1], append(bytes.Clone(raw), 0)} {
		if p, e := decodeReplication(ctx, bytes.NewReader(v), a, b); p != nil || e == nil {
			t.Fatal("partial accepted")
		}
	}
}

type testIdentity uint64

func (i testIdentity) ReplicationStream(uint64) uint64 { return uint64(i) }
func TestReplicationMap(t *testing.T) {
	path := filepath.Join(t.TempDir(), "map")
	ctx := t.Context()
	o, e := StageOwners(path, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer o.Abort()
	o.Observe(testIdentity(10), "plain", 10, 1)
	o.Observe(testIdentity(109), "one", 20, 2)
	o.Observe(testIdentity(109), "two", 20, 2)
	o.Observe(testIdentity(109), "split", 40, 1)
	s, e := o.Commit(ctx, 4)
	if e != nil || s.Rows != 3 {
		t.Fatal(s, e)
	}
	p := &ReplicationChanges{ids: []uint64{109}}
	if e = p.JoinOwners(ctx, path, s); e != nil || !p.Contains(20) || !p.Contains(40) || p.Contains(10) {
		t.Fatal(e)
	}
	for _, scenario := range []string{"cancel", "missing", "count"} {
		q, e := StageOwners(path, p)
		if e != nil {
			t.Fatal(e)
		}
		c, cancel := context.WithCancel(ctx)
		q.Observe(testIdentity(10), "plain", 10, 1)
		if scenario == "cancel" {
			cancel()
		}
		if scenario == "missing" {
			q.Observe(testIdentity(0), "bad", 10, 1)
		}
		expected := q.Files
		if scenario == "count" {
			expected++
		}
		if _, e = q.Commit(c, expected); e == nil {
			t.Fatal(scenario)
		}
		cancel()
		q.Abort()
		if e = p.JoinOwners(ctx, path, s); e != nil {
			t.Fatal(e)
		}
	}
	raw, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	raw[19] ^= 1
	for _, v := range [][]byte{raw, raw[:32], append(raw, 0)} {
		if e = os.WriteFile(path, v, 0600); e != nil {
			t.Fatal(e)
		}
		q := &ReplicationChanges{ids: []uint64{109}}
		if e = q.JoinOwners(ctx, path, s); e == nil || q.Contains(20) {
			t.Fatal("partial join")
		}
	}
}
