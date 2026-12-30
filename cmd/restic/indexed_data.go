package main

import (
	"path/filepath"
	"strings"

	"github.com/restic/restic/internal/apfs"
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// Keep archive names and pattern matching in the caller's namespace.
// Only project paths for volume, mount and cache identity checks.
func indexedWithin(root, name string) bool {
	return name == root || strings.HasPrefix(name, root+"/")
}

func indexedDataPath(name string) string {
	if !filepath.IsAbs(name) || filepath.Clean(name) != name {
		return ""
	}
	if indexedWithin(apfs.DefaultDataVolume, name) {
		return name
	}
	for _, prefix := range []string{"/Users", "/private"} {
		if indexedWithin(prefix, name) {
			return apfs.DefaultDataVolume + name
		}
	}
	return ""
}

func indexedTarget(volume, name string) bool {
	if volume == apfs.DefaultDataVolume {
		return indexedDataPath(name) != ""
	}
	return strings.HasPrefix(volume, "/Volumes/") && filepath.Clean(volume) == volume &&
		strings.HasPrefix(name, volume+"/") && filepath.Clean(name) == name
}

// A folded match can only veto reuse. Never use it to accept an
// exclusion, change a repository name or translate an inode.
func indexedFold(name string) string {
	return norm.NFD.String(cases.Fold().String(name))
}

// Do not assume a live mount is hidden by the read-only snapshot. A
// changed mount can alter selection without generating APFS records.
func (s *indexedCLI) dataBoundaryExcluded(physical string) bool {
	root := indexedDataPath(s.root)
	a, b := indexedFold(physical), indexedFold(root)
	if indexedWithin(a, b) {
		return false
	}
	if !indexedWithin(root, physical) {
		return !indexedWithin(b, a)
	}
	for name := s.root + strings.TrimPrefix(physical, root); name != s.root; name = filepath.Dir(name) {
		if !s.policy.Static(name) {
			return true
		}
	}
	return false
}

func (s *indexedCLI) dataMountAllowed(mount string) bool {
	if !filepath.IsAbs(mount) || filepath.Clean(mount) != mount {
		return false
	}
	if indexedWithin(apfs.DefaultDataVolume, mount) {
		return s.dataBoundaryExcluded(mount)
	}
	if indexedWithin(indexedFold(apfs.DefaultDataVolume), indexedFold(mount)) {
		return false
	}
	// Other members of the volume group are siblings of Data.
	if mount == "/" || indexedWithin("/System/Volumes", mount) || indexedWithin("/dev", mount) {
		return true
	}
	for _, link := range []string{"/var", "/tmp", "/etc"} {
		if indexedWithin(link, mount) {
			mount = "/private" + mount
			break
		}
	}
	return s.dataBoundaryExcluded(apfs.DefaultDataVolume + mount)
}
