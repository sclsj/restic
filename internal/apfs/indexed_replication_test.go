package apfs

import (
	"bytes"
	"slices"
	"testing"
)

func TestIndexedReceipts(t *testing.T) {
	raw, a, b := streamExample()
	unchecked, err := decodeReplication(t.Context(), bytes.NewReader(raw), a, b)
	if err != nil {
		t.Fatal(err)
	}
	noop := func(uint64) error { return nil }
	if unchecked.VisitIndexedIDs(noop) == nil {
		t.Fatal("guarded decode substituted for indexed decode")
	}
	checked, err := decodeReplication(WithIndexedReceipts(t.Context()), bytes.NewReader(raw), a, b)
	if err != nil {
		t.Fatal(err)
	}
	var got []uint64
	if err := checked.VisitIndexedIDs(func(id uint64) error { got = append(got, id); return nil }); err != nil || !slices.Equal(got, []uint64{109, 110, 112}) {
		t.Fatal(got, err)
	}
	for _, ids := range [][]uint64{{109, 110}, {109, 110, 111}, {109, 109, 112}, {112, 110, 109}} {
		bad := *checked
		bad.ids = ids
		if bad.VisitIndexedIDs(noop) == nil {
			t.Fatal("accepted corrupted projection", ids)
		}
	}
}
