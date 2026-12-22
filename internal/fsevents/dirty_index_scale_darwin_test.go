//go:build darwin

package fsevents

import (
	"fmt"
	"os"
	"runtime"
	"syscall"
	"testing"
	"time"
)

func TestDirtyIndexScale(t *testing.T) {
	if os.Getenv("RESTIC_TEST_DIRTY_SCALE") != "1300000" {
		t.Skip("opt-in synthetic event index comparison")
	}
	// 1.3 million unique invalidations for one million edits, in 55%
	// of 100,000 leaf directories. Include old and new names in the
	// same proportion as the ten-million-file CLI fixture.
	const groups = 1000
	leaf := func(g, d int) string {
		return fmt.Sprintf("/Users/example/Projects/scale/group-%04d/d-%02d", g, d)
	}
	entries := make([]DirtyEntry, 0, 1300000)
	var queries []string
	var want []bool
	query := func(p string, skip bool) {
		queries = append(queries, p)
		want = append(want, skip)
	}
	for g := range groups {
		for d := 0; d < 100; d++ {
			p := leaf(g, d)
			query(p, d >= 55)
			query(apfsDataVolumePrefix+p, d >= 55)
			query(p+"/unrelated", true)
			if d >= 55 {
				continue
			}
			n := 13
			if d < 5 {
				n = 130
			}
			for i := range n {
				q := fmt.Sprintf("%s/file-%03d", p, i)
				if (g+d)%2 == 0 {
					q = apfsDataVolumePrefix + q
				}
				entries = append(entries, DirtyEntry{Path: q, MustScanSubDirs: i%2 == 0})
				if i < 2 {
					query(q, false)
					query(q+"/child", i%2 != 0)
				}
			}
		}
	}
	if len(entries) != 1300000 {
		t.Fatal(len(entries))
	}
	type lookup interface{ ShouldSkipDir(string) bool }
	mem := func() runtime.MemStats {
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return m
	}
	cpu := func() time.Duration {
		var u syscall.Rusage
		if err := syscall.Getrusage(syscall.RUSAGE_SELF, &u); err != nil {
			t.Fatal(err)
		}
		return time.Duration(u.Utime.Nano() + u.Stime.Nano())
	}
	run := func(mode string) int64 {
		before := mem()
		var idx lookup
		var keys int
		startCPU := cpu()
		start := time.Now()
		if mode == "legacy" {
			old := legacyDirtyIndex(entries)
			idx, keys = old, len(old)
		} else {
			compact := NewDirtyPathIndex(entries)
			idx, keys = compact, len(compact.paths)
		}
		build := time.Since(start)
		buildCPU := cpu() - startCPU
		after := mem()
		retained := int64(after.HeapAlloc) - int64(before.HeapAlloc)
		var skips int
		startCPU = cpu()
		start = time.Now()
		for i, p := range queries {
			skip := idx.ShouldSkipDir(p)
			if skip != want[i] {
				t.Fatalf("mode=%s query=%s got skip=%v", mode, p, skip)
			}
			if skip {
				skips++
			}
		}
		elapsed := time.Since(start)
		lookupCPU := cpu() - startCPU
		runtime.KeepAlive(idx)
		t.Logf("DIRTY_INDEX mode=%s events=%d keys=%d retained_bytes=%d allocated_bytes=%d build_ms=%.3f build_cpu_ms=%.3f lookups=%d skips=%d lookup_ms=%.3f lookup_cpu_ms=%.3f",
			mode, len(entries), keys, retained, after.TotalAlloc-before.TotalAlloc, build.Seconds()*1000, buildCPU.Seconds()*1000, len(queries), skips, elapsed.Seconds()*1000, lookupCPU.Seconds()*1000)
		return retained
	}
	legacy := run("legacy")
	compact := run("compact")
	// Exclude all pre-generated fixture strings from both heap deltas.
	runtime.KeepAlive(entries)
	runtime.KeepAlive(queries)
	runtime.KeepAlive(want)
	if compact <= 0 || legacy <= 0 || compact*4 > legacy*3 {
		t.Fatalf("need >=25%% less retained heap, legacy=%d compact=%d", legacy, compact)
	}
}
