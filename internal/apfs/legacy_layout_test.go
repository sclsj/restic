package apfs

import (
	"encoding/json"
	"testing"

	"github.com/restic/restic/internal/restic"
)

func TestLegacySparseLayoutRejectsMalformedMetadata(t *testing.T) {
	id := restic.Hash([]byte("data"))
	lookup := func(h restic.BlobHandle) (uint, bool) { return 4, h.ID == id }
	for _, tc := range []struct {
		name, raw string
		size uint64
		blobs restic.IDs
	}{
		{"gap", `[{"offset":1,"length":4}]`, 5, restic.IDs{id}},
		{"overlap", `[{"offset":0,"length":4},{"offset":3,"length":2,"hole":true}]`, 5, restic.IDs{id}},
		{"negative", `[{"offset":0,"length":-1}]`, 4, nil},
		{"overflow", `[{"offset":0,"length":9223372036854775807,"hole":true}]`, 4, nil},
		{"short layout", `[{"offset":0,"length":4}]`, 5, restic.IDs{id}},
		{"crossing hole", `[{"offset":0,"length":2},{"offset":2,"length":2,"hole":true}]`, 4, restic.IDs{id}},
		{"missing blob", `[{"offset":0,"length":4}]`, 4, nil},
		{"extra blob", `[{"offset":0,"length":4}]`, 4, restic.IDs{id,id}},
		{"missing extents", `null`, 4, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := LegacySparseLayout(json.RawMessage(tc.raw), tc.size, tc.blobs, lookup); err == nil {
				t.Fatal("invalid legacy layout accepted")
			}
		})
	}
	layout, err := LegacySparseLayout(json.RawMessage(`[{"offset":0,"length":8,"hole":true}]`), 8, nil, lookup)
	if err != nil || len(layout) != 1 || layout[0].BlobIndex != -1 || layout[0].Length != 8 {
		t.Fatalf("all-hole file rejected: %+v %v", layout, err)
	}
}
