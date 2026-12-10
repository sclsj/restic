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
	Targets           []string
	Selection         string
	HasParentSnapshot bool
	ParentSnapshotID  string
	ParentSnapshotAt  time.Time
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

// ResolveIncrementalPlan chooses the fastest provably-safe incremental strategy among:
//  1. Live running fseventsd daemon (fine-grained file-level events)
//  2. Interrupted/restarted fseventsd recovery (uncommitted cursor or reboot replay)
//  3. Direct macOS /.fseventsd on-disk historical replay (coarse folder-level, matched to cursor or parent snapshot time)
//  4. Full stat-based scan fallback (never silently misses mutations)
func ResolveIncrementalPlan(ctx context.Context, req ResolveRequest, deps ResolverDeps) ResolveResult {
	now := req.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	maxAge := req.MaxDiskHistoryAge
	if maxAge <= 0 {
		maxAge = DefaultMaxDiskHistoryAge
	}

	var curUUID string
	if len(req.Targets) > 0 && deps.GetVolumeUUID != nil {
		curUUID, _ = deps.GetVolumeUUID(req.Targets[0])
	}
	var curKernelID uint64
	if deps.GetCurrentEventID != nil {
		curKernelID = deps.GetCurrentEventID()
	}

	fallback := func(reason string, nextID uint64, usedDaemon bool) ResolveResult {
		if nextID == 0 {
			nextID = curKernelID
		}
		return ResolveResult{
			Mode:           ModeFullScanFallback,
			Reason:         reason,
			DirtyIndex:     nil,
			NextCursor:     nextID,
			VolumeUUID:     curUUID,
			UsedDaemon:     usedDaemon,
			ShouldCommitID: nextID,
		}
	}

	// Explicit --force or first backup with no parent snapshot always requires a full baseline scan,
	// while still recording the current kernel FSEvents cursor + VolumeUUID for the NEXT incremental run.
	if req.ForceFullScan {
		return fallback("--force requested", curKernelID, false)
	}
	if !req.HasParentSnapshot {
		return fallback("no parent snapshot (recording baseline FSEvents cursor)", curKernelID, false)
	}
	if req.SavedCursor.Incomplete && req.SavedCursor.SnapshotID != "" && req.SavedCursor.SnapshotID == req.ParentSnapshotID {
		return fallback("parent snapshot was incomplete (had source read errors)", curKernelID, false)
	}
	if req.Selection != "" && req.SavedCursor.Selection != req.Selection {
		return fallback("backup selection/exclusions changed since last FSEvents cursor", curKernelID, false)
	}

	// Detect volume reformat / restore via persistent FSEvents UUID mismatch.
	if req.SavedCursor.VolumeUUID != "" && curUUID != "" && req.SavedCursor.VolumeUUID != curUUID {
		return fallback(
			fmt.Sprintf("volume FSEvents UUID changed (%s -> %s)", req.SavedCursor.VolumeUUID, curUUID),
			curKernelID,
			false,
		)
	}

	// Determine the anchor EventID: prefer saved cursor matching parent snapshot (or uncommitted cursor
	// from an interrupted run), otherwise derive from parentSnapshot.Time via /.fseventsd!
	sinceID := req.SavedCursor.EventID
	anchorSource := "saved cursor"

	// If the saved cursor came from a DIFFERENT snapshot than the parent snapshot we are diffing
	// against (e.g. parent was pruned or --parent was manually chosen), ignore the mismatched cursor
	// and re-anchor to the actual parent snapshot's timestamp.
	if sinceID > 0 && req.SavedCursor.SnapshotID != "" && req.ParentSnapshotID != "" &&
		req.SavedCursor.SnapshotID != req.ParentSnapshotID {
		sinceID = 0
		anchorSource = "parent snapshot timestamp (cursor bound to different snapshot)"
	}

	// 1) Try live / restarted restic fseventsd daemon first when we have a valid saved cursor.
	if deps.QueryDaemon != nil && sinceID > 0 {
		if resp, err := deps.QueryDaemon(ctx, sinceID, curUUID); err == nil && resp != nil {
			nextID := resp.CurrentEventID
			if nextID == 0 {
				nextID = curKernelID
			}
			if resp.VolumeUUID != "" && curUUID != "" && resp.VolumeUUID != curUUID {
				return fallback("daemon volume UUID mismatch", nextID, true)
			}
			if resp.FullScanRequired || !resp.HistoryDone || !coversTargets(resp.WatchPaths, req.Targets) {
				return fallback("daemon reported wrapped/dropped events or incomplete history window", nextID, true)
			}
			mode := ModeLiveDaemon
			reason := fmt.Sprintf("live fseventsd daemon (%d dirty entries since cursor %d)", len(resp.DirtyPaths), sinceID)
			if resp.ReplayedAfterRestart || resp.Mode == string(ModeInterruptedDaemon) {
				mode = ModeInterruptedDaemon
				reason = fmt.Sprintf("recovered fseventsd after restart/interruption (%d dirty entries since cursor %d)", len(resp.DirtyPaths), sinceID)
			}
			return ResolveResult{
				Mode:           mode,
				Reason:         reason,
				DirtyIndex:     NewDirtyPathIndex(resp.DirtyPaths),
				DirtyCount:     len(resp.DirtyPaths),
				NextCursor:     nextID,
				VolumeUUID:     firstNonEmpty(resp.VolumeUUID, curUUID),
				UsedDaemon:     true,
				ShouldCommitID: nextID,
			}
		}
	}

	// 2) Daemon not running (or no saved cursor yet): attempt direct on-disk /.fseventsd replay!
	if sinceID == 0 && !req.ParentSnapshotAt.IsZero() && deps.LookupIDBeforeTime != nil && len(req.Targets) > 0 {
		age := now.Sub(req.ParentSnapshotAt)
		if age < 0 || age <= maxAge {
			probeTime := req.ParentSnapshotAt.Add(-SnapshotTimeSafetyMargin)
			if lookedUp, err := deps.LookupIDBeforeTime(req.Targets[0], probeTime); err == nil && lookedUp > 0 {
				if curKernelID == 0 || lookedUp <= curKernelID {
					sinceID = lookedUp
					anchorSource = fmt.Sprintf("parent snapshot time %s (-%s margin)", req.ParentSnapshotAt.UTC().Format(time.RFC3339), SnapshotTimeSafetyMargin)
				}
			}
		} else {
			return fallback(fmt.Sprintf("parent snapshot age %s exceeds /.fseventsd retention limit %s", age.Round(time.Minute), maxAge), curKernelID, false)
		}
	}

	if sinceID > 0 && deps.ReplayFromDisk != nil && len(req.Targets) > 0 {
		resp, err := deps.ReplayFromDisk(ctx, req.Targets, sinceID, curUUID)
		if err == nil && resp != nil {
			nextID := resp.CurrentEventID
			if nextID == 0 {
				nextID = curKernelID
			}
			if !resp.FullScanRequired && resp.HistoryDone {
				return ResolveResult{
					Mode:           ModeDiskHistory,
					Reason:         fmt.Sprintf("direct /.fseventsd disk replay from %s (cursor %d -> %d, %d coarse dirty paths)", anchorSource, sinceID, nextID, len(resp.DirtyPaths)),
					DirtyIndex:     NewDirtyPathIndex(resp.DirtyPaths),
					DirtyCount:     len(resp.DirtyPaths),
					NextCursor:     nextID,
					VolumeUUID:     firstNonEmpty(resp.VolumeUUID, curUUID),
					UsedDaemon:     false,
					ShouldCommitID: 0,
				}
			}
			return fallback("on-disk /.fseventsd replay flagged wrapped/dropped/incomplete history", nextID, false)
		}
		return fallback(fmt.Sprintf("on-disk /.fseventsd replay unavailable (%v)", err), curKernelID, false)
	}

	return fallback("no valid FSEvents daemon or on-disk cursor available", curKernelID, false)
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
		plan.NextCursor = 0
		plan.ShouldCommitID = 0
		return
	}
	if plan.NextCursor == 0 || plan.NextCursor > preSnapshotCursor {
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
