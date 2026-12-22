package fsevents

import (
	"path"
	"path/filepath"
	"strings"
	"testing"
)

// Reference implementation from before alias compaction. Materialize
// both spellings and their ancestors independently, including deep upgrades.
type legacyDirtyPaths map[string]bool

func legacyDirtyIndex(entries []DirtyEntry) legacyDirtyPaths {
	paths := make(legacyDirtyPaths, 2*len(entries))
	add := func(p string, deep bool) {
		for {
			old, exists := paths[p]
			if !exists || (deep && !old) {
				paths[p] = deep
			}
			if exists || p == "/" {
				return
			}
			p, deep = path.Dir(p), false
		}
	}
	for _, e := range entries {
		if !filepath.IsAbs(e.Path) {
			add("/", true)
			continue
		}
		p := dirtyPathKey(normalizeSnapPath(e.Path))
		deep := e.MustScanSubDirs || e.Flags&(flagMustScanBit|flagItemRenamedBit|flagItemIsDirBit) != 0
		add(p, deep)
		switch {
		case p == "/" || p == dataVolumeKey:
			add("/", true)
		case strings.HasPrefix(p, dataVolumeKey+"/"):
			add(strings.TrimPrefix(p, dataVolumeKey), deep)
		default:
			add(dataVolumeKey+p, deep)
		}
	}
	return paths
}

func (paths legacyDirtyPaths) ShouldSkipDir(p string) bool {
	p = dirtyPathKey(normalizeSnapPath(p))
	if p == "" || p == "/" || p == dataVolumeKey {
		return false
	}
	if _, ok := paths[p]; ok {
		return false
	}
	for p = path.Dir(p); ; p = path.Dir(p) {
		if paths[p] {
			return false
		}
		if p == "/" {
			return true
		}
	}
}

func TestCompactDirtyIndexAliases(t *testing.T) {
	const d = apfsDataVolumePrefix
	paths := []string{
		"", "relative", "/", "/System", "/System/Volumes", "/System/Volume", "/Systematic",
		d, d + "x", d + "/System", d + "/System/Volumes", d + d, d + d + "/Users", d + d + d + "/Users/u",
		"/Users", "/Users/u", "/Users/u/child", "/Users/uc", "/UsErS/U//child/..", d + "/Users/u",
		"/tmp/X", "/private/tmp/x", d + "/private/tmp/x", d + "/tmp/x", "/VAR/X", "/etc/X",
		"/users/CAFÉ", d + "/Users/cafe\u0301", "/Users/ß", d + "/Users/ss",
	}
	var queries []string
	for _, p := range paths {
		for _, prefix := range []string{"", d} {
			queries = append(queries, prefix+p, prefix+p+"/child")
		}
	}
	check := func(events []DirtyEntry) {
		t.Helper()
		old, idx := legacyDirtyIndex(events), NewDirtyPathIndex(events)
		if idx.EntryCount() != len(events) {
			t.Fatal("wrong event count")
		}
		for _, q := range queries {
			if got, want := idx.ShouldSkipDir(q), old.ShouldSkipDir(q); got != want {
				t.Fatalf("events=%+v query=%q skip=%v expected %v", events, q, got, want)
			}
		}
	}
	check(nil)
	for _, p := range paths {
		check([]DirtyEntry{{Path: p}})
		check([]DirtyEntry{{Path: p, MustScanSubDirs: true}})
		// Same directory under both spellings, a previously observed
		// child, then a recursive upgrade, followed by a shallow repeat.
		check([]DirtyEntry{{Path: p + "/child"}, {Path: d + p}, {Path: p, Flags: flagItemRenamedBit}, {Path: p}})
	}
}
