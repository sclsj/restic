package apfs

import (
	"errors"
	"slices"
	"testing"
)

func TestNativeVisitCompleteAndAbort(t *testing.T) {
	n := NativeChanges{blocks: [][]uint64{{2, 9}, {19, 42}}}
	var seen []uint64
	if err := n.VisitIDs(func(id uint64) error { seen = append(seen, id); return nil }); err != nil || !slices.Equal(seen, []uint64{2, 9, 19, 42}) {
		t.Fatal(seen, err)
	}
	stop := errors.New("stop")
	calls := 0
	if err := n.VisitIDs(func(uint64) error { calls++; return stop }); !errors.Is(err, stop) || calls != 1 {
		t.Fatal(calls, err)
	}
}
