//go:build darwin && cgo

package fsevents

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// Replay synthetic device records through the real collector and Data
// resolver. The deadline is injected, so these times exclude native event
// delivery, any real waiting period and the subsequent backup traversal.
func TestDataReplayFallback(t *testing.T) {
	count, limit := 2048, 256
	if os.Getenv("RESTIC_TEST_DATA_REPLAY_SCALE") == "1040000" {
		count, limit = 1_040_000, maxEventPaths
	}
	const since = uint64(100)
	current := since + uint64(count) + 4
	req := ResolveRequest{
		Targets: []string{apfsDataVolumePrefix}, HasParentSnapshot: true, Selection: "S", ParentSnapshotID: "P",
		SnapshotSource: true, SourceBoundary: current - 1, SourceVolumeUUID: "V",
	}
	prev := DataBaseline{
		Cursor:  CursorState{BaselineVersion: BaselineVersion, EventID: since, Selection: "S", SnapshotID: "P", VolumeUUID: "V"},
		Recheck: map[string]bool{"/Users/test/cache": true},
	}
	// Repeated paths approximate churn. The number of grouped paths is
	// measured rather than fixed to a particular compaction algorithm.
	name := func(i int) string {
		n := i * 37 / 52
		return fmt.Sprintf("Users/test/Library/Application Support/fixture/group-%04d/leaf-%05d/file-%03d", n/12800, n/128, n%128)
	}
	for _, scenario := range []string{"valid", "empty-path", "timeout"} {
		t.Run(scenario, func(t *testing.T) {
			coverage, err := newDataCoverage([]mountCoverage{{apfsDataVolumePrefix, true}})
			if err != nil {
				t.Fatal(err)
			}
			hc := historyCollector{
				device: true, boundary: since, lastID: since, doneCh: make(chan struct{}),
				devicePaths: newPathCover(limit, maxEventBytes, false),
			}
			start := time.Now()
			for i := range count {
				hc.collectEvent(since+uint64(i), FlagItemModified, name(i))
			}
			collected := time.Since(start)
			retained := len(hc.devicePaths.paths)
			if hc.fullReq || !hc.overlap || hc.historyDone || hc.devicePaths.compactions == 0 || retained == 0 || retained > limit {
				t.Fatalf("expected a usable grouped prefix, retained=%d compactions=%d", retained, hc.devicePaths.compactions)
			}
			uuid := func(string) (string, error) { return "V", nil }
			var flushed, replayed bool
			deps := ResolverDeps{GetCurrentEventID: func() uint64 { return current }, GetVolumeUUID: uuid}
			deps.ReplayFromDisk = func(ctx context.Context, paths []string, cursor uint64, volume string) (*IPCResponse, error) {
				replayed = true
				if len(paths) != 1 || paths[0] != apfsDataVolumePrefix || cursor != since || volume != "V" {
					t.Fatal("unexpected replay domain")
				}
				if scenario == "empty-path" {
					hc.collectEvent(current-4, FlagItemModified, "")
					// A later valid callback and HistoryDone cannot repair the gap.
					hc.collectEvent(current-3, FlagItemCreated, "Users/test/after-gap")
				}
				if scenario == "timeout" {
					expired, cancel := context.WithDeadline(ctx, time.Time{})
					defer cancel()
					ctx = expired
				} else {
					hc.collectEvent(current-2, FlagHistoryDone, "")
				}
				resp, err := hc.finishReplay(ctx, current, volume, volume, func() uint64 {
					flushed = true
					return current + 1
				}, uuid)
				switch scenario {
				case "empty-path":
					if !hc.fullReq || err == nil || resp != nil || !strings.Contains(err.Error(), "unsafe events=true") {
						t.Fatalf("empty path did not invalidate all history: err=%v", err)
					}
				case "timeout":
					if !errors.Is(err, context.DeadlineExceeded) || resp == nil || !resp.FullScanRequired || resp.HistoryDone || len(resp.DirtyPaths) != 0 {
						t.Fatalf("timeout leaked partial history or lost deadline: err=%v", err)
					}
				}
				return resp, err
			}
			start = time.Now()
			plan := coverage.resolve(t.Context(), req, prev, true, deps)
			resolved := time.Since(start)
			if !replayed || flushed != (scenario != "timeout") || plan.UsedDaemon || plan.ShouldCommitID != 0 {
				t.Fatalf("unexpected delivery or pruning: %+v", plan)
			}
			if scenario == "valid" {
				if plan.Mode != ModeDiskHistory || plan.NextCursor != current+1 || plan.DirtyIndex == nil ||
					plan.DirtyIndex.ShouldSkipDir("/"+name(0)) || plan.DirtyIndex.ShouldSkipDir("/"+name(count-1)) ||
					!plan.DirtyIndex.ShouldSkipDir("/Users/clean") {
					t.Fatalf("matched control failed: %+v", plan)
				}
			} else {
				if plan.Mode != ModeFullScanFallback || plan.DirtyIndex != nil || plan.DirtyCount != 0 || plan.NextCursor != current {
					t.Fatalf("partial replay survived rejection: %+v", plan)
				}
				ClampCursorForAPFSSnapshot(&plan, req.SourceBoundary, true)
				if plan.NextCursor != req.SourceBoundary {
					t.Fatal("unsafe fallback cursor")
				}
				// Only a completed full reread could establish a new baseline.
				p := Publication{Plan: plan, SnapshotID: "new", Selection: "S", Published: true, WorkersComplete: true, CoverageVerified: true}
				if _, ok := p.Certificate(); ok {
					t.Fatal("certified incomplete fallback")
				}
			}
			t.Logf("DATA_REPLAY case=%s plan=%s prefix_events=%d compactions=%d retained=%d dirty=%d collect_seconds=%.6f resolve_seconds=%.6f",
				scenario, plan.Mode, count, hc.devicePaths.compactions, retained, plan.DirtyCount, collected.Seconds(), resolved.Seconds())
		})
	}
}
