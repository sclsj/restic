package main

import (
	"bytes"
	"context"
	"io"
	"testing"

	"github.com/restic/restic/internal/repository/crypto"
)

func TestIndexedFrameBinding(t *testing.T) {
	key := crypto.NewRandomKey()
	image := [32]byte{1}
	ctx := context.Background()
	size := int64(2*indexedFrame + 37)
	plain := bytes.Repeat([]byte{0xa5}, int(size))
	var sealed, out bytes.Buffer
	if err := copyIndexedImage(ctx, key, &sealed, bytes.NewReader(plain), image, size, true); err != nil {
		t.Fatal(err)
	}
	raw := sealed.Bytes()
	if err := copyIndexedImage(ctx, key, &out, bytes.NewReader(raw), image, size, false); err != nil || !bytes.Equal(out.Bytes(), plain) {
		t.Fatal("round trip", err)
	}
	frame := indexedFrame + (len(raw)-len(plain))/3
	changed := bytes.Clone(raw)
	changed[frame+7] ^= 1
	swapped := bytes.Clone(raw)
	copy(swapped, raw[frame:2*frame])
	copy(swapped[frame:], raw[:frame])
	for _, input := range [][]byte{raw[:len(raw)-1], append(bytes.Clone(raw), 0), changed, swapped, nil} {
		if copyIndexedImage(ctx, key, io.Discard, bytes.NewReader(input), image, size, false) == nil {
			t.Fatal("bad image accepted")
		}
	}
	if copyIndexedImage(ctx, key, io.Discard, bytes.NewReader(raw), [32]byte{2}, size, false) == nil ||
		copyIndexedImage(ctx, key, io.Discard, bytes.NewReader(raw), image, size-1, false) == nil ||
		copyIndexedImage(ctx, crypto.NewRandomKey(), io.Discard, bytes.NewReader(raw), image, size, false) == nil {
		t.Fatal("bad binding accepted")
	}
}
