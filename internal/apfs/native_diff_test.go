package apfs

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/restic/restic/internal/fsevents"
)

func TestNativePairBinding(t *testing.T) {
	old := &SnapshotHandle{Name: "a", UUID: "uuid-a"}
	newer := &SnapshotHandle{Name: "b", UUID: "uuid-b"}
	for _, tc := range []struct {
		x, y int
		name string
		ok   bool
	}{{1, 2, "b", true}, {2, 1, "b", false}, {1, 1, "b", false}, {0, 2, "b", false}, {1, 2, "c", false}} {
		raw := []byte(fmt.Sprintf(`{"Snapshots":[{"SnapshotName":"a","SnapshotUUID":"uuid-a","SnapshotXID":%d},{"SnapshotName":%q,"SnapshotUUID":"uuid-b","SnapshotXID":%d}]}`, tc.x, tc.name, tc.y))
		a, b, err := nativeXIDs(raw, old, newer)
		if (err == nil) != tc.ok || tc.ok && (a != 1 || b != 2) {
			t.Fatalf("pair %+v: %d %d %v", tc, a, b, err)
		}
	}
}

func TestNativePaginationAndFailure(t *testing.T) {
	first := make([]nativeRecord, nativeBatch)
	for i := range first {
		first[i] = nativeRecord{uint64(i + 1), 2}
	}
	lookup := func(_ context.Context, _ int, id uint64) ([]nativeName, error) {
		return []nativeName{{DefaultDataVolume + fmt.Sprintf("/a/f%d", id), false}}, nil
	}
	for _, tc := range []struct {
		name     string
		tail     []nativeRecord
		cursor   uint64
		fail, ok bool
	}{
		{"short final", []nativeRecord{{1001, 1}}, 1000, false, true},
		{"exact multiple", nil, 1000, false, true},
		{"repeated ID", []nativeRecord{{1000, 2}}, 1000, false, false},
		{"backwards", []nativeRecord{{999, 2}}, 1000, false, false},
		{"driver failure", nil, 1000, true, false},
		{"stalled", nil, 0, false, false},
		{"wrong cursor", nil, 1001, false, false},
		{"bad kind", []nativeRecord{{1001, 4}}, 1000, false, false},
		{"oversize", make([]nativeRecord, nativeBatch+1), 1000, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page := func(cursor uint64) ([]nativeRecord, uint64, error) {
				if cursor == 0 {
					return first, tc.cursor, nil
				}
				if tc.fail {
					return nil, 0, errors.New("unavailable")
				}
				return tc.tail, 1001, nil
			}
			got, err := buildNativePlan(t.Context(), 10, 11, page, lookup, false)
			if (err == nil) != tc.ok || (got != nil) != tc.ok {
				t.Fatalf("invalid result err=%v", err)
			}
			if tc.ok && (got.Stats.Pages != 2 || len(got.Entries) != nativeBatch+len(tc.tail)) {
				t.Fatal("incomplete diff")
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if p, err := buildNativePlan(ctx, 1, 2, nil, nil, false); p != nil || !errors.Is(err, context.Canceled) {
		t.Fatal("canceled enumeration accepted")
	}
}

func TestNativeCoverage(t *testing.T) {
	const root = DefaultDataVolume
	page := func(uint64) ([]nativeRecord, uint64, error) {
		return []nativeRecord{{3, 2}, {20, 2}, {21, 2}, {22, 2}, {23, 1}, {24, 3}}, 24, nil
	}
	lookup := func(_ context.Context, side int, id uint64) ([]nativeName, error) {
		switch id {
		case 3:
			return []nativeName{{root, true}}, nil
		case 20:
			return []nativeName{{root + []string{"/before", "/after"}[side], true}}, nil
		case 21:
			return []nativeName{{root + "/a/x", false}, {root + "/b/y", false}}, nil
		case 22:
			return []nativeName{{root + "/meta", true}}, nil
		case 23:
			if side == 1 {
				return []nativeName{{root + "/new", true}}, nil
			}
		case 24:
			if side == 0 {
				return []nativeName{{root + "/cache/Cachedir.Tag", false}}, nil
			}
		}
		return nil, errors.New("unexpected lookup")
	}
	plan, err := buildNativePlan(t.Context(), 1, 2, page, lookup, true)
	if err != nil {
		t.Fatal(err)
	}
	if plan.WalkIDs != nil || plan.Stats.ExtraLinks != 2 {
		t.Fatalf("unexpected %+v", plan.Stats)
	}
	idx := fsevents.NewDirtyPathIndex(plan.Entries)
	for _, p := range []string{"/before/file", "/after/file", "/a/x", "/b/y", "/new/file", "/cache/sibling", "/meta"} {
		if idx.ShouldSkipDir(root + p) {
			t.Errorf("missed %s", p)
		}
	}
	for _, p := range []string{"/meta/child", "/a/unrelated", "/quiet"} {
		if !idx.ShouldSkipDir(root + p) {
			t.Errorf("overinvalidated %s", p)
		}
	}
}

func TestNativeUnresolvedAndInvalidNames(t *testing.T) {
	page := func(uint64) ([]nativeRecord, uint64, error) {
		return []nativeRecord{{10, 1}, {11, 2}, {12, 3}}, 12, nil
	}
	for _, test := range []string{"missing", "outside", "error"} {
		lookup := func(_ context.Context, _ int, id uint64) ([]nativeName, error) {
			if id == 11 {
				switch test {
				case "missing":
					return nil, nil
				case "outside":
					return []nativeName{{"/outside", false}}, nil
				default:
					return nil, errors.New("permission denied")
				}
			}
			return []nativeName{{DefaultDataVolume + "/ok", false}}, nil
		}
		p, err := buildNativePlan(t.Context(), 1, 2, page, lookup, false)
		if test == "missing" {
			if err != nil || len(p.WalkIDs) != 3 || p.Entries != nil || p.Stats.Unresolved != 1 {
				t.Fatalf("unsafe walk plan %+v %v", p, err)
			}
			for i := uint64(10); i <= 12; i++ {
				if _, ok := p.WalkIDs[i]; !ok {
					t.Errorf("lost inode %d", i)
				}
			}
		} else if p != nil || err == nil {
			t.Error("ambiguous comparison must be discarded")
		}
	}
}

func TestNativeLinkEnumeration(t *testing.T) {
	for _, tc := range []struct {
		names []string
		ok    bool
	}{{[]string{"a", "b"}, true}, {[]string{"b", "a"}, true}, {[]string{"a"}, false}, {[]string{"a", "a"}, false}, {[]string{"b", "c"}, false}, {[]string{"a", "b", "c"}, false}} {
		next := func(i uint64) (uint64, nativeName, error) {
			if i >= uint64(len(tc.names)) {
				return 0, nativeName{}, nil
			}
			return i + 1, nativeName{tc.names[i], false}, nil
		}
		got, err := nativeAliases(t.Context(), nativeName{"a", false}, 2, next, 0)
		if (err == nil) != tc.ok || tc.ok && len(got) != 2 {
			t.Errorf("%v: %v", tc, err)
		}
	}
}

func TestNativeBuildScope(t *testing.T) {
	for _, tc := range []struct {
		build           string
		inspect, backup bool
	}{
		{"21G651", true, true}, {"24H241", true, false}, {"25G342", true, false},
		{"24H242", false, false}, {"", false, false}, {"25G342-extra", false, false},
	} {
		if nativeBuildAllowed(tc.build, true) != tc.inspect || nativeBuildAllowed(tc.build, false) != tc.backup {
			t.Fatalf("unexpected native policy for %q", tc.build)
		}
	}
}
