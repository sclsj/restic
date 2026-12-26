package fsevents

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"
)

// DataBaseline is stored only in the repository-authenticated local cache.
// Recheck holds directories with selection dependencies, including items
// absent from the parent tree. A false value requires listing the directory,
// true requires a recursive scan (e.g. a cache signature or mount boundary).
type DataBaseline struct {
	Cursor     CursorState
	Recheck    map[string]bool
	Increments uint
}

const maxRechecks = 32768
const maxIncrements = 30

// DataCoverage belongs to one immutable view. Keep both the previous and
// current mount paths dirty so an unmount cannot hide newly exposed data.
type DataCoverage struct {
	mounts  []string
	mu      sync.Mutex
	recheck pathCover
	invalid bool
}

func newDataCoverage(mounts []mountCoverage) (*DataCoverage, error) {
	c := &DataCoverage{recheck: newPathCover(maxRechecks, maxRecheckBytes, true)}
	found := false
	for _, m := range mounts {
		if m.path == apfsDataVolumePrefix && m.sameDevice {
			found = true
			continue
		}
		if m.path == "/" && !m.sameDevice {
			continue
		} // sealed system root is the parent
		if !validDataPath(m.path) || topologyPath(m.path) == "/" {
			return nil, fmt.Errorf("ambiguous Data volume mount")
		}
		c.mounts = append(c.mounts, m.path)
		c.record(m.path, true)
	}
	if !found || c.invalid {
		return nil, fmt.Errorf("unverified Data volume mount table")
	}
	slices.Sort(c.mounts)
	return c, nil
}

func validDataPath(p string) bool {
	return filepath.IsAbs(p) && filepath.Clean(p) == p && utf8.ValidString(p) && !strings.ContainsRune(p, 0)
}

func (c *DataCoverage) record(dir string, recursive bool) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.invalid {
		return
	}
	if !validDataPath(dir) {
		c.invalid = true
		return
	}
	var flags uint32
	if recursive {
		flags = flagMustScanBit
	}
	c.invalid = !c.recheck.add(dir, flags)
}

// RecheckParent makes the next backup re-evaluate exclusions even if an
// excluded cloud placeholder or Time Machine xattr changes without an event.
func (c *DataCoverage) RecheckParent(item string) {
	if c != nil && filepath.Dir(item) != apfsDataVolumePrefix {
		c.record(filepath.Dir(item), false)
	}
}
func (c *DataCoverage) RecheckCache(dir string) { c.record(dir, true) }

func (c *DataCoverage) Unchanged(volumeUUID string) bool {
	if c == nil || volumeUUID == "" {
		return false
	}
	now, err := InspectDataVolume()
	if err != nil || !slices.Equal(now.mounts, c.mounts) {
		return false
	}
	id, err := GetVolumeUUID(apfsDataVolumePrefix)
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.invalid && err == nil && id == volumeUUID
}

func (c *DataCoverage) Baseline(cert CursorState, prev DataBaseline) (DataBaseline, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.invalid {
		return DataBaseline{}, fmt.Errorf("cannot represent all exclusion dependencies")
	}
	b := DataBaseline{Cursor: cert, Recheck: make(map[string]bool, len(c.recheck.paths))}
	for p, flags := range c.recheck.paths {
		b.Recheck[p] = flags&flagMustScanBit != 0
	}
	if cert.Mode == string(ModeDiskHistory) {
		b.Increments = prev.Increments + 1
	}
	return b, nil
}

// ResolveDataVolume deliberately bypasses host-wide daemon cursors. A
// device-relative stream covers both firmlink and raw Data paths.
func (c *DataCoverage) ResolveDataVolume(ctx context.Context, req ResolveRequest, prev DataBaseline, excludeCaches bool) ResolveResult {
	deps := DefaultResolverDeps(nil)
	deps.GetCurrentEventID = DataEventID
	deps.ReplayFromDisk = ReplayDataVolume
	return c.resolve(ctx, req, prev, excludeCaches, deps)
}

func (c *DataCoverage) resolve(ctx context.Context, req ResolveRequest, prev DataBaseline, excludeCaches bool, deps ResolverDeps) ResolveResult {
	deps.QueryDaemon = nil
	req.SavedCursor = prev.Cursor
	scheduled := prev.Increments >= maxIncrements
	if c == nil || !req.SnapshotSource || len(req.Targets) != 1 || req.Targets[0] != apfsDataVolumePrefix ||
		scheduled || prev.Recheck == nil || len(prev.Recheck) > maxRechecks {
		req.ForceFullScan = true
	}
	req.InvalidateCacheMarkers = excludeCaches
	plan := resolveHistory(ctx, req, deps)
	if scheduled {
		plan.Reason = fmt.Sprintf("periodic full read after %d accelerated backups", maxIncrements)
	} else if prev.Recheck == nil && !req.HasParentSnapshot {
		plan.Reason = "no parent snapshot"
	} else if prev.Recheck == nil {
		plan.Reason = "missing or invalid Data volume baseline"
	}
	if plan.DirtyIndex != nil {
		for p, deep := range prev.Recheck {
			if !validDataPath(p) {
				plan.Mode = ModeFullScanFallback
				plan.Reason = "invalid dependency path"
				plan.DirtyIndex = nil
				plan.DirtyCount = 0
				return plan
			}
			plan.DirtyIndex.addEntry(DirtyEntry{Path: p, MustScanSubDirs: deep})
		}
		for _, p := range c.mounts {
			plan.DirtyIndex.addEntry(DirtyEntry{Path: p, MustScanSubDirs: true})
		}
	}
	return finishPlan(req, plan)
}
