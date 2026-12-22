package fsevents

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"
)

// The independent slow oracle uses the former boundary-aware prefix rule.
// Build both aliases explicitly so the oracle is independent of compact keys.
func TestRecursiveIndexMatchesPrefixOracle(t *testing.T) {
	rng := rand.New(rand.NewSource(8157))
	for round := 0; round < 80; round++ {
		var events []DirtyEntry
		for i := 0; i < 100; i++ {
			p := fmt.Sprintf("/Users/alice/d%d/sub%d", rng.Intn(50), rng.Intn(8))
			if i%3 == 0 {
				p = "/System/Volumes/Data" + p
			}
			events = append(events, DirtyEntry{Path: p, MustScanSubDirs: i%2 == 0})
		}
		if round%20 == 0 {
			events = append(events, DirtyEntry{Path: "/"})
		}
		index := NewDirtyPathIndex(events)
		oracle := legacyDirtyIndex(events)
		for j := 0; j < 200; j++ {
			p := fmt.Sprintf("/Users/alice/d%d/sub%d/child", rng.Intn(100), rng.Intn(8))
			if j%3 == 0 {
				p = "/System/Volumes/Data" + p
			}
			n := dirtyPathKey(normalizeSnapPath(p))
			_, ancestor := oracle[n]
			want := !ancestor
			for prefix, deep := range oracle {
				if !deep {
					continue
				}
				if prefix == "/" || n == prefix || strings.HasPrefix(n, prefix+"/") {
					want = false
					break
				}
			}
			if got := index.ShouldSkipDir(p); got != want {
				t.Fatalf("round=%d path=%s got=%v want=%v", round, p, got, want)
			}
		}
	}
}

func BenchmarkDirtyPathIndexLookup(b *testing.B) {
	for _, n := range []int{100, 10000, 100000} {
		entries := make([]DirtyEntry, n)
		for i := range entries {
			entries[i] = DirtyEntry{Path: fmt.Sprintf("/Users/alice/dirty%d", i), MustScanSubDirs: true}
		}
		index := NewDirtyPathIndex(entries)
		oracle := legacyDirtyIndex(entries)
		p := "/Users/alice/clean/subfolder/file"
		b.Run(fmt.Sprintf("events=%d/ancestor-map", n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if !index.ShouldSkipDir(p) {
					b.Fatal("clean path invalidated")
				}
			}
		})
		b.Run(fmt.Sprintf("events=%d/prefix-scan-reference", n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				norm := dirtyPathKey(normalizeSnapPath(p))
				for prefix, deep := range oracle {
					if !deep {
						continue
					}
					if prefix == "/" || norm == prefix || strings.HasPrefix(norm, prefix+"/") {
						b.Fatal("clean path invalidated")
					}
				}
			}
		})
	}
}
