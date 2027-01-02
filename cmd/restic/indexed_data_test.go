//go:build !windows

package main

import (
	"testing"

	"github.com/restic/restic/internal/apfs"
)

func TestIndexedDataSelection(t *testing.T) {
	const d = apfs.DefaultDataVolume
	for path, want := range map[string]string{
		d: d, d + "/Users/Example": d + "/Users/Example",
		"/Users": d + "/Users", "/Users/Example": d + "/Users/Example",
		"/private/tmp/example": d + "/private/tmp/example",
		"/": "", "/User": "", "/Users2": "", "/users/x": "",
		d + "2/Users": "", "/var/tmp": "", "/tmp": "", "/etc": "",
		"/Users/Example/..": "", "/Users//Example": "", "/Users/": "",
		"/System": "", "/Volumes/x": "", "Users/Example": "",
	} {
		if got := indexedDataPath(path); got != want || indexedTarget(d, path) != (want != "") {
			t.Errorf("projection %q = %q, want %q", path, got, want)
		}
	}
	if !indexedTarget("/Volumes/Source", "/Volumes/Source/x") ||
		indexedTarget("/Volumes/Source", "/Volumes/Source2/x") ||
		indexedTarget("/Volumes/Source", "/Volumes/Source") {
		t.Fatal("dedicated volume boundary")
	}
}

func TestIndexedDataBoundaries(t *testing.T) {
	const d = apfs.DefaultDataVolume
	s := &indexedCLI{root: d}
	s.policy.Static = func(p string) bool {
		return p != d+"/Volumes" && p != d+"/private/var/run" && p != d+"/home" &&
			p != d+"/Users/a/.cache/restic-state"
	}
	for name, want := range map[string]bool{
		"/System/Volumes/data/Users": false,
		"/System/Volumes/VM": true, "/Volumes/lab": true, "/home": true,
		d + "/Volumes/lab": true, d + "/home": true, "/var/run/restic-apfs/x": true,
		"/private/var/run/restic-apfs/x": true, d + "/private/var/run/restic-apfs/x": true,
		"/Users/a": false, d + "/Users/a": false, "/Volumes2/lab": false,
		"/private/var/runaway": false, "/Users/a/../b": false, "": false,
		"/Users/a/.cache/restic-state": true, "/Users/a/.cache/restic-state2": false,
	} {
		if got := s.dataMountAllowed(name); got != want {
			t.Errorf("Data mount %q allowed=%v", name, got)
		}
	}
	s.root = "/Users/a"
	s.policy.Static = func(p string) bool { return p != "/Users/a/excluded" }
	for name, want := range map[string]bool{
		"/Users": false, "/Users/a": false, "/Users/ab": true, "/Users/b": true,
		d + "/Users/a/mount": false, "/Users/A/mount": false,
		d + "/Users/a/excluded/mount": true, "/Users/a/excluded/mount": true,
		d + "/Users/a/excluded2/mount": false,
	} {
		if got := s.dataMountAllowed(name); got != want {
			t.Errorf("firmlink mount %q allowed=%v", name, got)
		}
	}
	s.root = "/Users/Café"
	if s.dataMountAllowed(d + "/Users/Cafe\u0301/child") {
		t.Fatal("normalization ambiguity accepted")
	}
}
