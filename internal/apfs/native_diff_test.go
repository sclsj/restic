package apfs

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

func TestNativePages(t *testing.T) {
	page := make([]nativeRecord, nativeBatch)
	for i := range page {
		page[i] = nativeRecord{uint64(i + 1), 1}
	}
	for _, test := range []struct {
		name   string
		tail   []nativeRecord
		cursor uint64
		err    error
		cancel bool
		valid  bool
	}{
		{"full final page", nil, nativeBatch, nil, false, true},
		{"short tail", []nativeRecord{{1002, 2}, {1005, 3}}, nativeBatch, nil, false, true},
		{"late failure", nil, nativeBatch, errors.New("failed page"), false, false},
		{"blocked cancel", nil, nativeBatch, nil, true, false},
		{"wrong cursor", nil, nativeBatch + 1, nil, false, false},
		{"no progress", nil, 0, nil, false, false},
		{"duplicate", []nativeRecord{{nativeBatch, 2}}, nativeBatch, nil, false, false},
		{"backward", []nativeRecord{{nativeBatch - 1, 3}}, nativeBatch, nil, false, false},
		{"bad kind", []nativeRecord{{nativeBatch + 1, 0}}, nativeBatch, nil, false, false},
		{"oversized", make([]nativeRecord, nativeBatch+1), nativeBatch, nil, false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			calls := 0
			got, err := collectNative(ctx, func(cursor uint64) ([]nativeRecord, uint64, error) {
				calls++
				if calls == 1 {
					return page, test.cursor, nil
				}
				if calls > 2 || cursor != nativeBatch {
					t.Fatalf("cursor=%d calls=%d", cursor, calls)
				}
				if test.cancel {
					cancel()
				}
				return test.tail, cursor, test.err
			})
			if test.valid {
				if err != nil || got == nil || got.Pages != 2 || got.Added != nativeBatch || got.Count() != nativeBatch+len(test.tail) || got.Modified+got.Deleted != len(test.tail) {
					t.Fatalf("bad page result %v", err)
				}
			} else if err == nil || got != nil {
				t.Fatal("partial or invalid plan accepted")
			}
		})
	}
}

func TestNativeIdentity(t *testing.T) {
	a, b := &SnapshotHandle{Name: "a", UUID: "X"}, &SnapshotHandle{Name: "b", UUID: "Y"}
	for _, tc := range []struct {
		a, b  int
		valid bool
	}{{1, 3, true}, {0, 1, false}, {2, 1, false}, {1, 1, false}} {
		raw := []byte(fmt.Sprintf(`{"Snapshots":[{"SnapshotName":"a","SnapshotUUID":"x","SnapshotXID":%d},{"SnapshotName":"b","SnapshotUUID":"Y","SnapshotXID":%d}]}`, tc.a, tc.b))
		_, _, err := nativeXIDs(raw, a, b)
		if (err == nil) != tc.valid {
			t.Fatalf("XID pair %v: %v", tc, err)
		}
		_, _, err = nativeXIDs(raw, &SnapshotHandle{Name: "a", UUID: "other"}, b)
		if err == nil {
			t.Fatal("accepted replaced source")
		}
	}
	if nativeBuildAllowed("") || nativeBuildAllowed("21G652") || nativeBuildAllowed("25G342x") {
		t.Fatal("unexpected private ABI allowed")
	}
}

func FuzzNativePage(f *testing.F) {
	f.Add([]byte{1, 1, 2, 2, 3, 3})
	f.Add([]byte{255, 1, 255, 3})
	f.Fuzz(func(t *testing.T, raw []byte) {
		if len(raw) > 2*nativeBatch {
			return
		}
		valid := true
		var rows []nativeRecord
		for i := 0; i+1 < len(raw); i += 2 {
			if raw[i] == 0 || raw[i+1] < 1 || raw[i+1] > 3 || i > 0 && raw[i-2] >= raw[i] {
				valid = false
			}
			rows = append(rows, nativeRecord{uint64(raw[i]), raw[i+1]})
		}
		got, err := collectNative(t.Context(), func(uint64) ([]nativeRecord, uint64, error) { return rows, 0, nil })
		if valid != (err == nil) || valid != (got != nil) {
			t.Fatal("page validation disagrees with reference")
		}
		if valid && len(rows) != got.Count() {
			t.Fatal("lost object ID")
		}
		if valid {
			for _, r := range rows {
				if !got.Contains(r.id) {
					t.Fatal("lookup missed an ID")
				}
			}
			for _, missing := range []uint64{0, 256, ^uint64(0)} {
				if got.Contains(missing) {
					t.Fatal("spurious ID")
				}
			}
		}
	})
}

func TestNativeCompactIndex(t *testing.T) {
	// Cross the previous one-million-entry limit and exercise the exact last page, including the required empty terminator.
	for _, extra := range []bool{false, true} {
		batch := make([]nativeRecord, nativeBatch)
		pages := 0
		got, err := collectNative(t.Context(), func(cursor uint64) ([]nativeRecord, uint64, error) {
			if cursor != uint64(pages*nativeBatch*2) {
				t.Fatalf("unexpected cursor %d", cursor)
			}
			if pages == maxNativeIDs/nativeBatch {
				if extra {
					return []nativeRecord{{cursor + 2, 2}}, cursor, nil
				}
				return nil, cursor, nil
			}
			for i := range batch {
				batch[i] = nativeRecord{cursor + uint64(i+1)*2, 2}
			}
			pages++
			return batch, batch[len(batch)-1].id, nil
		})
		if extra {
			if err == nil || got != nil {
				t.Fatal("accepted overflowing prefix")
			}
			continue
		}
		if err != nil || got == nil || got.Count() != maxNativeIDs || got.Pages != pages+1 {
			t.Fatalf("wrong compact result, error %v", err)
		}
		for page := 0; page < pages; page++ {
			first := uint64(page*nativeBatch*2 + 2)
			last := first + 2*(nativeBatch-1)
			if !got.Contains(first) || !got.Contains(last) || got.Contains(first-1) || got.Contains(last+1) {
				t.Fatal("page boundary lookup failed", page)
			}
		}
	}
}
