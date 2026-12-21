package fsevents

import (
	"context"
	"fmt"
	"time"
)

// HistoricalInvalidations supplies extra reasons to reread individual files.
// A legacy WAL has no authenticated parent/dependency certificate. Never pass
// the resulting index to the subtree planner or publish the historical ID.
func HistoricalInvalidations(ctx context.Context, start time.Time, uuid string, bound uint64) (*DirtyPathIndex, error) {
	return historicalInvalidations(ctx, start, uuid, bound, time.Now(), dataEventIDAt, ReplayDataVolume)
}

func historicalInvalidations(ctx context.Context, start time.Time, uuid string, bound uint64, now time.Time, lookup func(time.Time) uint64, replay func(context.Context, []string, uint64, string) (*IPCResponse, error)) (*DirtyPathIndex, error) {
	if start.IsZero() || start.After(now) || uuid == "" || bound <= 1 || bound == ^uint64(0) {
		return nil, fmt.Errorf("invalid historical source boundary")
	}
	since := lookup(start.Add(-SnapshotTimeSafetyMargin))
	if since <= 1 || since > bound {
		return nil, fmt.Errorf("no retained Data history before the legacy backup")
	}
	resp, err := replay(ctx, []string{apfsDataVolumePrefix}, since, uuid)
	if err != nil {
		return nil, err
	}
	if resp == nil || resp.FullScanRequired || !resp.HistoryDone || resp.VolumeUUID != uuid || resp.CurrentEventID < bound || resp.CurrentEventID == ^uint64(0) || resp.MinEventID > since {
		return nil, fmt.Errorf("incomplete historical Data replay")
	}
	idx := newDirtyPathIndex(len(resp.DirtyPaths))
	for _, e := range resp.DirtyPaths {
		if !validDataPath(e.Path) {
			return nil, fmt.Errorf("invalid historical Data path")
		}
		e.MustScanSubDirs = true
		idx.addEntry(e)
	}
	return idx, ctx.Err()
}
