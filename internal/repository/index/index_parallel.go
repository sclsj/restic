package index

import (
	"context"
	"runtime"
	"sync"

	"github.com/restic/restic/internal/restic"
)

// ForAllIndexes loads all index files in parallel and calls the given callback.
// It is guaranteed that the function is not run concurrently. If the callback
// returns an error, this function is cancelled and also returns that error.
func ForAllIndexes(ctx context.Context, lister restic.Lister, repo restic.LoaderUnpacked,
	fn func(id restic.ID, index *Index, err error) error) error {

	return forNewIndexes(ctx, lister, repo, nil, fn)
}

// Only the backup loader implements this optional path. Check and repair
// continue to decode the original repository objects.
type cachedFileLoader interface {
	LoadIndexFile(context.Context, restic.ID) (*Index, error)
}

func forNewIndexes(ctx context.Context, lister restic.Lister, repo restic.LoaderUnpacked, loaded restic.IDSet,
	fn func(id restic.ID, index *Index, err error) error) error {
	// A worker may hold both decompressed JSON and the decoded entries.
	// Bound that cost independently of CPU count and backend connections.
	workerCount := min(repo.Connections()+uint(runtime.GOMAXPROCS(0)), 6)

	var m sync.Mutex
	return restic.ParallelList(ctx, lister, restic.IndexFile, workerCount, func(ctx context.Context, id restic.ID, _ int64) error {
		// Check before fetching, authenticating and decoding the file.
		if loaded.Has(id) {
			return nil
		}
		var err error
		var idx *Index

		if loader, ok := repo.(cachedFileLoader); ok {
			idx, err = loader.LoadIndexFile(ctx, id)
		} else {
			var buf []byte
			buf, err = repo.LoadUnpacked(ctx, restic.IndexFile, id)
			if err == nil {
				idx, err = DecodeIndex(buf, id)
			}
		}

		m.Lock()
		defer m.Unlock()
		return fn(id, idx, err)
	})
}
