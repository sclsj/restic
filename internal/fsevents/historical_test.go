package fsevents

import (
	"context"
	"testing"
	"time"
)

func TestHistoricalInvalidations(t *testing.T) {
	now := time.Now()
	start := now.Add(-24 * time.Hour)
	since := uint64(40)
	lookup := func(at time.Time) uint64 {
		if !at.Equal(start.Add(-time.Minute)) {
			t.Fatal(at)
		}
		return since
	}
	good := IPCResponse{VolumeUUID: "device", CurrentEventID: 150, HistoryDone: true, DirtyPaths: []DirtyEntry{{Path: "/Users/A"}}}
	resp := good
	replay := func(_ context.Context, roots []string, id uint64, uuid string) (*IPCResponse, error) {
		if id != 40 || uuid != "device" || len(roots) != 1 || roots[0] != apfsDataVolumePrefix {
			t.Fatal(id, uuid, roots)
		}
		return &resp, nil
	}
	run := func() (*DirtyPathIndex, error) {
		return historicalInvalidations(t.Context(), start, "device", 100, now, lookup, replay)
	}
	idx, err := run()
	if err != nil || idx.ShouldSkipDir(apfsDataVolumePrefix+"/Users/A/child") || !idx.ShouldSkipDir("/Users/B") {
		t.Fatalf("bad invalidations %v %v", idx, err)
	}
	for _, change := range []func(*IPCResponse){
		func(r *IPCResponse) { r.VolumeUUID = "other" }, func(r *IPCResponse) { r.FullScanRequired = true },
		func(r *IPCResponse) { r.HistoryDone = false }, func(r *IPCResponse) { r.MinEventID = 41 },
		func(r *IPCResponse) { r.CurrentEventID = 99 }, func(r *IPCResponse) { r.DirtyPaths = []DirtyEntry{{Path: "relative"}} },
	} {
		resp = good
		change(&resp)
		if i, e := run(); e == nil || i != nil {
			t.Fatal("accepted incomplete history")
		}
	}
	resp = good
	for _, since = range []uint64{0, 1, 101, ^uint64(0)} {
		if i, e := run(); e == nil || i != nil {
			t.Fatal("accepted unsafe boundary")
		}
	}
}
