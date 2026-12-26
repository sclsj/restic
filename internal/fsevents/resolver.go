package fsevents

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

// IncrementalMode identifies which FSEvents diff strategy was selected for a backup run.
type IncrementalMode string

const (
	// ModeParentScan visits all source paths. Events may veto individual file reuse.
	ModeParentScan IncrementalMode = "parent-scan"
	// ModeLiveDaemon uses fine-grained file-level events from a running restic fseventsd daemon.
	ModeLiveDaemon IncrementalMode = "live-daemon"
	// ModeInterruptedDaemon recovers cleanly after a daemon restart/reboot or interrupted backup
	// using the uncommitted cursor and merged daemon history.
	ModeInterruptedDaemon IncrementalMode = "interrupted-daemon"
	// ModeDiskHistory directly reads macOS's on-disk /.fseventsd database (coarse folder-level)
	// when restic fseventsd is not running, anchored to either the saved cursor or parent snapshot time.
	ModeDiskHistory IncrementalMode = "disk-history"
	// ModeFullScanFallback falls back to restic's standard stat-based incremental tree scan when
	// no valid FSEvents window exists (first backup, --force, UUID mismatch, wrapped/dropped events, or stale snapshot).
	ModeFullScanFallback IncrementalMode = "full-scan-fallback"
)

const (
	// DefaultMaxDiskHistoryAge bounds how far back snapshot-timestamp anchored /.fseventsd lookup is trusted.
	DefaultMaxDiskHistoryAge = 30 * 24 * time.Hour
	// SnapshotTimeSafetyMargin rewinds the timestamp lookup slightly before parent snapshot creation
	// so mutations racing snapshot start are guaranteed to be included in the replay window.
	SnapshotTimeSafetyMargin = 60 * time.Second
)

// ResolveRequest describes the backup context needed to select an FSEvents strategy.
type ResolveRequest struct {
	InvalidateCacheMarkers bool
	AllowMetadataUpgrade bool // fresh immutable source with strict file identity checks
	Targets           []string
	Selection         string
	HasParentSnapshot bool
	ParentSnapshotID  string
	ParentSnapshotAt  time.Time // informational; never authorizes subtree reuse
	SnapshotSource    bool
	SourceBoundary    uint64
	SourceVolumeUUID  string
	ForceFullScan     bool
	SavedCursor       CursorState
	MaxDiskHistoryAge time.Duration
	Now               time.Time
}

// ResolveResult contains the chosen mode, optional DirtyPathIndex (nil means full scan),
// and the new cursor metadata to persist once the backup commits cleanly.
type ResolveResult struct {
	Mode           IncrementalMode
	Reason         string
	DirtyIndex     *DirtyPathIndex
	ParentInvalidations *DirtyPathIndex // vetoes only, never authorizes a directory skip
	DirtyCount     int
	NextCursor     uint64
	VolumeUUID     string
	UsedDaemon     bool
	ShouldCommitID uint64
}

// ResolverDeps abstracts OS / IPC dependencies so all 4 FSEvents modes and edge cases
// can be deterministically verified on both macOS and Linux.
type ResolverDeps struct {
	QueryDaemon        func(ctx context.Context, sinceID uint64, volUUID string) (*IPCResponse, error)
	ReplayFromDisk     func(ctx context.Context, watchPaths []string, sinceID uint64, expectedUUID string) (*IPCResponse, error)
	GetCurrentEventID  func() uint64
	GetVolumeUUID      func(path string) (string, error)
	LookupIDBeforeTime func(path string, t time.Time) (uint64, error)
}

// DefaultResolverDeps wires real macOS CoreServices + Unix socket client implementations.
func DefaultResolverDeps(client *Client) ResolverDeps {
	return ResolverDeps{
		QueryDaemon: func(ctx context.Context, sinceID uint64, volUUID string) (*IPCResponse, error) {
			if client == nil {
				return nil, fmt.Errorf("fsevents: nil client")
			}
			return client.QueryDirtyPathsWithUUID(ctx, sinceID, volUUID)
		},
		ReplayFromDisk:     ReplayFromDisk,
		GetCurrentEventID:  GetCurrentEventID,
		GetVolumeUUID:      GetVolumeUUID,
		LookupIDBeforeTime: LookupEventIDBeforeTime,
	}
}

// coversTargets accepts only watches on the requested directory or an ancestor.
func coversTargets(roots, targets []string) bool {
	if len(roots) == 0 || len(targets) == 0 {
		return false
	}
	canonical := func(p string) string {
		p = normalizeSnapPath(p)
		if p == apfsDataVolumePrefix {
			return "/"
		}
		if strings.HasPrefix(p, apfsDataVolumePrefix+"/") {
			return strings.TrimPrefix(p, apfsDataVolumePrefix)
		}
		return p
	}
	for _, target := range targets {
		covered := false
		for _, root := range roots {
			if !filepath.IsAbs(root) || !filepath.IsAbs(target) {
				continue
			}
			r, t := canonical(root), canonical(target)
			if r == "/" || r == t || strings.HasPrefix(t, r+"/") {
				covered = true
				break
			}
		}
		if !covered {
			return false
		}
	}
	return true
}

// baselineRejection is the fail-closed authorization gate. A local cursor is
// a certificate for one exact successfully committed parent, not a hint about
// another snapshot's completeness or selection. Missing certificates (including
// old versions and lost caches) require a traversal.
func baselineRejection(req ResolveRequest, volumeUUID string, currentID uint64) string {
	c := req.SavedCursor
	switch {
	case req.ForceFullScan:
		return "--force or unsafe source requested traversal"
	case !req.HasParentSnapshot:
		return "no parent snapshot"
	case c.Incomplete:
		return "previous baseline was incomplete"
	case c.BaselineVersion != BaselineVersion && !(c.BaselineVersion == 5 && req.AllowMetadataUpgrade && req.SnapshotSource):
		return "missing or obsolete baseline certificate"
	case req.ParentSnapshotID == "" || c.SnapshotID != req.ParentSnapshotID:
		return "baseline certificate belongs to a different parent"
	case req.Selection == "" || c.Selection != req.Selection:
		return "backup selection cannot be proven equivalent"
	case volumeUUID == "" || c.VolumeUUID != volumeUUID:
		return "source volume identity cannot be proven equivalent"
	case c.EventID == 0 || currentID == 0 || c.EventID > currentID:
		return "invalid or unknown baseline event boundary"
	case req.SnapshotSource && (req.SourceBoundary == 0 || req.SourceVolumeUUID != volumeUUID || c.EventID > req.SourceBoundary):
		return "parent boundary is not valid for the immutable source snapshot"
	default:
		return ""
	}
}

// ResolveIncrementalPlan authorizes reuse only with an exact certified baseline
// and complete event coverage. A parent timestamp is deliberately NOT a
// substitute: timestamps prove neither completeness nor equivalent selection.
func ResolveIncrementalPlan(ctx context.Context, req ResolveRequest, deps ResolverDeps) ResolveResult {
	return finishPlan(req, resolveHistory(ctx, req, deps))
}

// A v5 certificate predates Darwin metadata capture. Even with complete history, every node must be rebuilt. Apply this after adding Data volume dependencies.
func finishPlan(req ResolveRequest, plan ResolveResult) ResolveResult {
	if req.SavedCursor.BaselineVersion != BaselineVersion && plan.DirtyIndex != nil {
		plan.Mode = ModeParentScan
		plan.Reason = "refreshing Darwin metadata on all paths with " + plan.Reason
		plan.ParentInvalidations = plan.DirtyIndex
		plan.DirtyIndex = nil
		plan.ShouldCommitID = 0
	}
	return plan
}

func resolveHistory(ctx context.Context, req ResolveRequest, deps ResolverDeps) ResolveResult {
	var curUUID string
	if len(req.Targets) > 0 && deps.GetVolumeUUID != nil {
		for _, target := range req.Targets {
			uuid, err := deps.GetVolumeUUID(target)
			if err != nil || uuid == "" || (curUUID != "" && curUUID != uuid) {
				curUUID = ""
				break
			}
			curUUID = uuid
		}
	}
	var curKernelID uint64
	if deps.GetCurrentEventID != nil {
		curKernelID = deps.GetCurrentEventID()
	}

	// Traversals establish their boundary before reading source data, never
	// at a later daemon response. Unknown volumes cannot be certified.
	fallback := func(reason string, usedDaemon bool) ResolveResult {
		id := curKernelID
		if curUUID == "" {
			id = 0
		}
		return ResolveResult{
			Mode:           ModeFullScanFallback,
			Reason:         reason,
			NextCursor:     id,
			VolumeUUID:     curUUID,
			UsedDaemon:     usedDaemon,
			ShouldCommitID: 0, // a fallback never authorizes pruning an unverified event window
		}
	}
	if reason := baselineRejection(req, curUUID, curKernelID); reason != "" {
		return fallback(reason, false)
	}
	sinceID := req.SavedCursor.EventID
	if deps.QueryDaemon != nil {
		if resp, err := deps.QueryDaemon(ctx, sinceID, curUUID); err == nil && resp != nil {
			// A reported drop can affect macOS's persistent history as well.
			// A successful HistoryDone on another stream cannot repair it.
			if reason := coverageRejection(resp, curUUID, curKernelID, sinceID, req.Targets, true); reason != "" {
				return fallback("daemon cannot establish complete event coverage ("+reason+")", true)
			}
			mode := ModeLiveDaemon
			if resp.ReplayedAfterRestart || resp.Mode == string(ModeInterruptedDaemon) {
				mode = ModeInterruptedDaemon
			}
			return ResolveResult{
				Mode:           mode,
				Reason:         fmt.Sprintf("certified daemon history (%d dirty entries since cursor %d)", len(resp.DirtyPaths), sinceID),
				DirtyIndex:     NewDirtyPathIndex(resp.DirtyPaths),
				DirtyCount:     len(resp.DirtyPaths),
				NextCursor:     resp.CurrentEventID,
				VolumeUUID:     curUUID,
				UsedDaemon:     true,
				ShouldCommitID: resp.CurrentEventID,
			}
		}
	}
	if deps.ReplayFromDisk != nil {
		resp, err := deps.ReplayFromDisk(ctx, req.Targets, sinceID, curUUID)
		if err != nil {
			return fallback(fmt.Sprintf("on-disk event replay unavailable (%v)", err), false)
		}
		if reason := coverageRejection(resp, curUUID, curKernelID, sinceID, req.Targets, false); reason != "" {
			return fallback("on-disk replay cannot establish complete event coverage ("+reason+")", false)
		}
		// Disk history may contain coarse directory events; recursively
		// invalidate every reported path rather than miss changed descendants.
		idx := newDirtyPathIndex(len(resp.DirtyPaths))
		for _, entry := range resp.DirtyPaths {
			entry.MustScanSubDirs = true
			idx.addEntry(entry)
			if req.InvalidateCacheMarkers && dirtyPathKey(filepath.Base(entry.Path)) == "cachedir.tag" {
				idx.addEntry(DirtyEntry{Path: filepath.Dir(entry.Path), MustScanSubDirs: true})
			}
		}
		reason := fmt.Sprintf("certified disk history (%d dirty entries since cursor %d)", idx.EntryCount(), sinceID)
		if resp.HistoryCompactions != 0 {
			reason += fmt.Sprintf(", grouped paths %d times", resp.HistoryCompactions)
		}
		return ResolveResult{
			Mode:       ModeDiskHistory,
			Reason:     reason,
			DirtyIndex: idx,
			DirtyCount: idx.EntryCount(),
			NextCursor: resp.CurrentEventID,
			VolumeUUID: curUUID,
		}
	}
	return fallback("no valid FSEvents history available", false)
}

// ClampCursorForAPFSSnapshot guarantees that an APFS snapshot backup never saves or
// commits an FSEvents cursor newer than the conservative EventID captured before the
// APFS snapshot was created. If preSnapshotCursor is 0 (unknown boundary on a resumed
// snapshot), both NextCursor and ShouldCommitID are cleared so no edits can be skipped.
func ClampCursorForAPFSSnapshot(plan *ResolveResult, preSnapshotCursor uint64, hasAPFSSnapshot bool) {
	if plan == nil || !hasAPFSSnapshot {
		return
	}
	if preSnapshotCursor == 0 {
		plan.Mode = ModeFullScanFallback
		plan.Reason = "unknown immutable source boundary"
		plan.DirtyIndex = nil
		plan.ParentInvalidations = nil
		plan.DirtyCount = 0
		plan.NextCursor = 0
		plan.ShouldCommitID = 0
		return
	}
	if plan.NextCursor > preSnapshotCursor {
		plan.NextCursor = preSnapshotCursor
	}
	if plan.ShouldCommitID > preSnapshotCursor {
		plan.ShouldCommitID = preSnapshotCursor
	}
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
