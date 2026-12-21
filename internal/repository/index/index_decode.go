//go:build !go1.27

package index

import (
	"encoding/json"

	"github.com/restic/restic/internal/repository/pack"
	"github.com/restic/restic/internal/restic"
)

// CacheDecoder separates cache records with different JSON acceptance rules.
const CacheDecoder = "json1"

// decodeIndexJSON unserializes an index using encoding/json.
func decodeIndexJSON(buf []byte) (*Index, error) {
	idxJSON := &jsonIndex{}

	err := json.Unmarshal(buf, idxJSON)
	if err != nil {
		return nil, err
	}

	idx := NewIndex()
	// The JSON decoder already materialized the blobs. Size each table once
	// instead of rehashing every decoded file repeatedly.
	var counts [restic.NumBlobTypes]int
	for _, p := range idxJSON.Packs {
		for i := range p.Blobs {
			counts[p.Blobs[i].Type]++
		}
	}
	for typ, count := range counts {
		idx.byType[typ].preallocate(count)
	}
	idx.packs = make(restic.IDs, 0, len(idxJSON.Packs))
	for _, p := range idxJSON.Packs {
		packID := idx.addToPacks(p.ID)

		for _, blob := range p.Blobs {
			idx.store(packID, pack.Blob{
				BlobHandle: restic.BlobHandle{
					Type: blob.Type,
					ID:   blob.ID},
				Offset:             blob.Offset,
				Length:             blob.Length,
				UncompressedLength: blob.UncompressedLength,
			})
		}
	}
	return idx, nil
}
