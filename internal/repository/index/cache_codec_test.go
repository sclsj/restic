package index

import (
	"bytes"
	"encoding/binary"
	"math"
	"testing"

	"github.com/restic/restic/internal/repository/pack"
	"github.com/restic/restic/internal/restic"
	rtest "github.com/restic/restic/internal/test"
)

func TestCompactIndexCodec(t *testing.T) {
	idx := NewIndex()
	h := restic.NewRandomBlobHandle()
	tree := restic.BlobHandle{Type: restic.TreeBlob, ID: h.ID}
	p := restic.NewRandomID()
	idx.StorePack(p, pack.Blobs{
		{BlobHandle: h, Length: 100},
		{BlobHandle: h, Offset: 100, Length: 101, UncompressedLength: 1000},
		{BlobHandle: tree, Offset: 201, Length: math.MaxUint32, UncompressedLength: math.MaxUint32},
		{BlobHandle: h, Offset: math.MaxUint32, Length: math.MaxUint32},
		{BlobHandle: h, Offset: 27, Length: 89},
	})
	idx.StorePack(p, pack.Blobs{{BlobHandle: h, Offset: 27, Length: 89}})
	idx.StorePack(restic.NewRandomID(), nil)
	id := restic.NewRandomID()
	if idx.AppendCache(nil, id) != nil {
		t.Fatal("accepted unpersisted index")
	}
	idx.Finalize()
	rtest.OK(t, idx.SetID(id))
	if idx.AppendCache(nil, restic.NewRandomID()) != nil {
		t.Fatal("accepted wrong ID")
	}
	b := idx.AppendCache(nil, id)
	out := DecodeCache(b, id)
	if out == nil || !out.Final() {
		t.Fatal("invalid round trip")
	}
	rtest.Equals(t, idx.packs, out.packs)
	rtest.Equals(t, idx.ids, out.ids)
	for _, v := range []restic.BlobHandle{h, tree} {
		rtest.Equals(t, idx.Lookup(v, nil), out.Lookup(v, nil))
	}
	for i := range b {
		if DecodeCache(b[:i], id) != nil {
			t.Fatalf("accepted truncation at %d", i)
		}
	}
	for _, bad := range [][]byte{append(bytes.Clone(b), 0), bytes.Repeat([]byte{0xff}, 12)} {
		if DecodeCache(bad, id) != nil {
			t.Fatal("accepted invalid record")
		}
	}
	// One data blob without any packs, invalid pack number, wide offset,
	// overflowed length or a malformed varint.
	for _, fields := range [][]uint64{{1, 0, 1, 0}, {1, 0, 0, 1 << 32}, {1 << 33, 0}, {0, 1 << 32}, {math.MaxUint64, 0}} {
		buf := make([]byte, 12+32+32)
		buf[0], buf[4] = 1, 1
		for _, v := range fields {
			buf = binary.AppendUvarint(buf, v)
		}
		if DecodeCache(buf, id) != nil {
			t.Fatalf("accepted invalid location %v", fields)
		}
	}
}
