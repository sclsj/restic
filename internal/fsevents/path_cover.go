package fsevents

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
)

// A pathCover stores exact invalidations until either budget is reached.
// It may widen a set of paths to a recursive scan of a shared directory.
// It must never evict a path merely because it ran out of space.
type pathCover struct {
	paths                    map[string]uint32
	used, maxPaths, maxBytes int
	compactions              int
	certificate              bool
}

const (
	maxEventPaths = 65536
	maxEventBytes = 8 << 20
	// Leave space in the 4 MiB encrypted certificate for identity and framing.
	maxRecheckBytes = (4 << 20) - (16 << 10)
)

func newPathCover(count, bytes int, certificate bool) pathCover {
	return pathCover{paths: make(map[string]uint32), maxPaths: count, maxBytes: bytes, certificate: certificate}
}

func (c *pathCover) cost(p string) int {
	if !c.certificate {
		return len(p)
	}
	// Match JSON key escaping, including control characters and HTML escapes.
	key, _ := json.Marshal(p)
	return len(key) + len(":false,")
}

// add requires an absolute, validated and clean path. False means the
// caller must reject the entire plan or withhold its certificate.
func (c *pathCover) add(p string, flags uint32) bool {
	if old, ok := c.paths[p]; ok {
		c.paths[p] = old | flags
		return true
	}
	if c.compactions != 0 {
		for i := strings.LastIndexByte(p, '/'); i > 0; i = strings.LastIndexByte(p[:i], '/') {
			if c.paths[p[:i]]&flagMustScanBit != 0 {
				return true
			}
		}
	}
	c.paths[p] = flags
	c.used += c.cost(p)
	for len(c.paths) > c.maxPaths || c.used > c.maxBytes {
		if !c.compact() {
			return false
		}
	}
	return true
}

// sharedDirectory returns the length of the longest common path ending
// on a component boundary. The inputs are distinct absolute paths.
func sharedDirectory(a, b string) int {
	n := min(len(a), len(b))
	last := 1
	for i := 0; i < n; i++ {
		if a[i] != b[i] {
			return last
		}
		if a[i] == '/' && i > 0 {
			last = i
		}
	}
	if (len(a) > n && a[n] == '/') || (len(b) > n && b[n] == '/') {
		return n
	}
	return last
}

// Sort only at the budget boundary. Join adjacent names sharing the
// longest directory prefixes first. The median cuts the number of entries
// at least in half without promoting every isolated change to its parent.
func (c *pathCover) compact() bool {
	if len(c.paths) < 2 {
		return false
	}
	keys := make([]string, 0, len(c.paths))
	for p := range c.paths {
		keys = append(keys, p)
	}
	slices.Sort(keys)
	lengths := make([]int, len(keys)-1)
	for i := range lengths {
		lengths[i] = sharedDirectory(keys[i], keys[i+1])
	}
	slices.Sort(lengths)
	cutoff := lengths[(len(lengths)-1)/2]
	if cutoff <= 1 {
		return false
	}
	next := newPathCover(c.maxPaths, c.maxBytes, c.certificate)
	next.compactions = c.compactions + 1
	for i := 0; i < len(keys); {
		p := keys[i]
		flags := c.paths[p]
		prefix := len(p)
		j := i + 1
		for ; j < len(keys); j++ {
			n := sharedDirectory(keys[j-1], keys[j])
			if n < cutoff {
				break
			}
			prefix = min(prefix, n)
			flags |= c.paths[keys[j]] | flagMustScanBit
		}
		if j > i+1 {
			p = strings.Clone(p[:prefix])
			// Never merge across the physical Data root or an ancestor of it.
			// There is no useful pruning left in that case.
			folded := dirtyPathKey(p)
			if folded == dataVolumeKey || strings.HasPrefix(dataVolumeKey, folded+"/") {
				return false
			}
		}
		if _, exists := next.paths[p]; !exists {
			next.used += next.cost(p)
		}
		next.paths[p] |= flags
		i = j
	}
	*c = next
	return true
}

// Device callbacks normally have relative paths. Invalidate both
// interpretations of absolute mount events. Never clean away a traversal
// component or accept an unlocatable event during compaction.
func (c *pathCover) addDeviceEvent(p string, flags uint32) bool {
	if filepath.IsAbs(p) {
		if !validDataPath(p) || p == "/" || !c.add(p, flags) {
			return false
		}
		p = strings.TrimPrefix(p, "/")
	}
	if p == "" || p == "." || p == ".." || strings.HasPrefix(p, "../") || filepath.Clean(p) != p {
		return false
	}
	physical := apfsDataVolumePrefix + "/" + p
	return validDataPath(physical) && c.add(physical, flags)
}
