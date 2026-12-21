package fsevents

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestCoverCompactionOnlyWidens(t *testing.T) {
	// Compare against every original invalidation, including mixed-depth
	// entries, directory aliases and near-prefix names in arbitrary order.
	rng := rand.New(rand.NewSource(712))
	for round := 0; round < 30; round++ {
		c := newPathCover(48, 4096, false)
		var original []DirtyEntry
		for i := 0; i < 350; i++ {
			zone := []string{"a", "a-1", "a1", "A", "é", "e\u0301"}[rng.Intn(6)]
			p := fmt.Sprintf("/Users/test/busy/%s/set-%d/f-%d", zone, rng.Intn(25), rng.Intn(50))
			if i%7 == 0 {
				p = apfsDataVolumePrefix + p
			}
			if i%9 == 0 {
				p += "/extra/node"
			}
			if i%17 == 0 {
				p += "/CACHEDIR.TAG"
			}
			deep := rng.Intn(2) == 0
			flags := uint32(0)
			if deep {
				flags = flagMustScanBit
			}
			if !c.add(p, flags) {
				t.Fatal("unexpected root fallback")
			}
			original = append(original, DirtyEntry{Path: p, MustScanSubDirs: deep})
			if len(c.paths) > c.maxPaths || c.used > c.maxBytes {
				t.Fatal("budget exceeded")
			}
		}
		if c.compactions == 0 {
			t.Fatal("did not compact")
		}
		idx := newDirtyPathIndex(len(c.paths))
		for p, flags := range c.paths {
			idx.addEntry(DirtyEntry{Path: p, Flags: flags})
		}
		for _, e := range original {
			for _, alias := range []string{"", apfsDataVolumePrefix} {
				p := alias + strings.TrimPrefix(e.Path, apfsDataVolumePrefix)
				if idx.ShouldSkipDir(p) || idx.ShouldSkipDir(p[:strings.LastIndexByte(p, '/')]) || (e.MustScanSubDirs && idx.ShouldSkipDir(p+"/descendant")) {
					t.Fatalf("round %d lost %q", round, p)
				}
			}
		}
		if !idx.ShouldSkipDir(apfsDataVolumePrefix + "/Users/test/busy-other") {
			t.Fatal("unrelated sibling included")
		}
	}
}

func TestDeviceCoverBoundaries(t *testing.T) {
	for _, p := range []string{"", "/", "..", ".", "../x", "x/../y", "a//b", "/a/../b", "a\x00b", "x/\xff"} {
		c := newPathCover(10, 4096, false)
		if c.addDeviceEvent(p, 0) {
			t.Fatalf("accepted invalid path %q", p)
		}
	}
	c := newPathCover(2, 4096, false)
	if !c.addDeviceEvent("a", 0) || !c.addDeviceEvent("b", 0) || c.addDeviceEvent("c", 0) {
		t.Fatal("volume-wide overflow must require full read")
	}
	c = newPathCover(4, 1024, false)
	if !c.addDeviceEvent("/Users/test/file", 0) || !c.addDeviceEvent("/Users/test/file", flagMustScanBit) {
		t.Fatal("duplicate failed")
	}
	for _, p := range []string{"/Users/test/file", apfsDataVolumePrefix + "/Users/test/file"} {
		if c.paths[p]&flagMustScanBit == 0 {
			t.Fatal("missed flag upgrade or alias")
		}
	}
	if !c.addDeviceEvent("Users/test/file/other", 0) {
		t.Fatal("nested path failed")
	}
	if sharedDirectory("/a/dir", "/a/directory") != len("/a") || sharedDirectory("/a/dir", "/a/dir/file") != len("/a/dir") {
		t.Fatal("not a component boundary")
	}
}

func TestDependencyCoverBudgetAndRefresh(t *testing.T) {
	coverage, err := newDataCoverage([]mountCoverage{{apfsDataVolumePrefix, true}})
	if err != nil {
		t.Fatal(err)
	}
	// Escaped characters force a byte-budget compaction before the count limit.
	for i := 0; i < 12500; i++ {
		coverage.RecheckParent(fmt.Sprintf("%s/Users/u/cloud/%s-%d/file", apfsDataVolumePrefix, strings.Repeat("<", 64), i))
	}
	coverage.RecheckCache(apfsDataVolumePrefix + "/Users/u/cache")
	base, err := coverage.Baseline(CursorState{Mode: string(ModeDiskHistory)}, DataBaseline{Increments: maxIncrements - 1})
	if err != nil || coverage.recheck.compactions == 0 || base.Increments != maxIncrements {
		t.Fatalf("expected bounded last increment: %v", err)
	}
	raw, err := json.Marshal(base)
	if err != nil || len(raw) >= 4<<20 {
		t.Fatal("oversize certificate")
	}
	if !base.Recheck[apfsDataVolumePrefix+"/Users/u/cloud"] || !base.Recheck[apfsDataVolumePrefix+"/Users/u/cache"] {
		t.Fatal("lost recursive dependencies")
	}
	coverage.RecheckParent(apfsDataVolumePrefix + "/Users/u/new/item")
	if _, ok := base.Recheck[apfsDataVolumePrefix+"/Users/u/new"]; ok {
		t.Fatal("published baseline mutated")
	}
	plan := coverage.resolve(t.Context(), ResolveRequest{Targets: []string{apfsDataVolumePrefix}, SnapshotSource: true}, base, true, ResolverDeps{})
	if plan.DirtyIndex != nil || !strings.Contains(plan.Reason, "periodic full read") {
		t.Fatal("missed scheduled read")
	}
	reset, err := coverage.Baseline(CursorState{Mode: string(ModeFullScanFallback)}, base)
	if err != nil || reset.Increments != 0 {
		t.Fatal("full read did not reset counter")
	}
}

func TestDataHistoryBurstNineMillion(t *testing.T) {
	if os.Getenv("RESTIC_TEST_CHECKPOINT_SCALE") != "9000000" {
		t.Skip("large synthetic workload")
	}
	const groups, dirtyGroups, dirs, files = 4500, 500, 250, 8
	name := func(g, d, f int) string { return fmt.Sprintf("Users/test/group-%05d/d%03d/file-%d", g, d, f) }
	start := time.Now()
	cover := newPathCover(maxEventPaths, maxEventBytes, false)
	peak, peakBytes := 0, 0
	for g := range dirtyGroups {
		for d := range dirs {
			for f := range files {
				if !cover.addDeviceEvent(name(g, d, f), 0) {
					t.Fatal("lost complete device history")
				}
				peak = max(peak, len(cover.paths))
				peakBytes = max(peakBytes, cover.used)
			}
		}
	}
	collect := time.Since(start)
	if cover.compactions == 0 || peak > maxEventPaths || peakBytes > maxEventBytes {
		t.Fatal("collector did not stay within budgets")
	}
	coverage, err := newDataCoverage([]mountCoverage{{apfsDataVolumePrefix, true}})
	if err != nil {
		t.Fatal(err)
	}
	entries := make([]DirtyEntry, 0, len(cover.paths))
	for p, fl := range cover.paths {
		entries = append(entries, DirtyEntry{Path: p, Flags: fl})
	}
	req := ResolveRequest{Targets: []string{apfsDataVolumePrefix}, HasParentSnapshot: true, ParentSnapshotID: "P", Selection: "S", SnapshotSource: true, SourceBoundary: 20, SourceVolumeUUID: "V"}
	prev := DataBaseline{Cursor: CursorState{BaselineVersion: BaselineVersion, EventID: 10, SnapshotID: "P", Selection: "S", VolumeUUID: "V"}, Recheck: map[string]bool{}}
	deps := ResolverDeps{GetCurrentEventID: func() uint64 { return 30 }, GetVolumeUUID: func(string) (string, error) { return "V", nil },
		ReplayFromDisk: func(context.Context, []string, uint64, string) (*IPCResponse, error) {
			return &IPCResponse{HistoryDone: true, CurrentEventID: 30, VolumeUUID: "V", DirtyPaths: entries, HistoryCompactions: cover.compactions}, nil
		}}
	heap := func() uint64 { runtime.GC(); var m runtime.MemStats; runtime.ReadMemStats(&m); return m.HeapAlloc }
	before := heap()
	start = time.Now()
	plan := coverage.resolve(t.Context(), req, prev, true, deps)
	build := time.Since(start)
	after := heap()
	runtime.KeepAlive(entries)
	runtime.KeepAlive(cover)
	if plan.DirtyIndex == nil || plan.Mode != ModeDiskHistory {
		t.Fatal(plan.Reason)
	}
	start = time.Now()
	for g := range groups {
		group := fmt.Sprintf("%s/Users/test/group-%05d", apfsDataVolumePrefix, g)
		if plan.DirtyIndex.ShouldSkipDir(group) != (g >= dirtyGroups) {
			t.Fatalf("wrong group decision %d", g)
		}
		if g >= dirtyGroups {
			continue
		}
		for d := range dirs {
			for f := range files {
				if plan.DirtyIndex.ShouldSkipDir(apfsDataVolumePrefix + "/" + name(g, d, f)) {
					t.Fatalf("missed mutation %d/%d/%d", g, d, f)
				}
			}
		}
	}
	t.Logf("BURST_PLAN files=%d events=%d eligible_to_skip=%d compactions=%d retained=%d peak_paths=%d peak_key_bytes=%d index_heap_delta_MiB=%.2f collect=%s build=%s check=%s", groups*dirs*files, dirtyGroups*dirs*files, (groups-dirtyGroups)*dirs*files, cover.compactions, len(entries), peak, peakBytes, float64(int64(after)-int64(before))/(1<<20), collect, build, time.Since(start))
}
