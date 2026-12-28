package main

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"time"

	"github.com/restic/restic/internal/apfs"
	"github.com/restic/restic/internal/data"
	"github.com/restic/restic/internal/fsevents"
	"github.com/restic/restic/internal/repository"
	"github.com/restic/restic/internal/restic"
)

const replicationVersion = "replication-owner-walk-v1"

type replicationBaseline struct {
	Host   string
	Cursor fsevents.CursorState
	Owners apfs.OwnerSeal
}

type replicationBackup struct {
	path, selection, host, volume string
	owners                        *apfs.OwnerIndex
	changes                       *apfs.ReplicationChanges
	withNative                    bool
	native                        *apfs.NativeChanges
}

func (n *replicationBackup) load(ctx context.Context, r *repository.Repository, cur *apfs.SnapshotHandle, parent *data.Snapshot) (*apfs.ReplicationChanges, error) {
	var b replicationBaseline
	if parent == nil || parent.ID() == nil || parent.ID().IsNull() || parent.Tree == nil || parent.Tree.IsNull() ||
		json.Unmarshal(r.LoadAPFSDiffBaseline(n.path, n.selection), &b) != nil || parent.Hostname != n.host || b.Host != n.host ||
		b.Cursor.Mode != replicationVersion || b.Cursor.APFSSnapshotUUID == cur.UUID ||
		!apfs.SnapshotDiffBaselineMatches(b.Cursor, parent.ID().String(), n.selection, n.volume) {
		return nil, fmt.Errorf("absent or incompatible authenticated parent mapping")
	}
	old, err := apfs.CreateOrResumeSnapshot(ctx, apfs.SnapshotConfig{VolumePath: cur.VolumePath, ExistingName: b.Cursor.APFSSnapshotName, ExistingUUID: b.Cursor.APFSSnapshotUUID, BorrowExisting: true})
	if err != nil {
		return nil, err
	}
	changes, native, e := compareGuardedPair(ctx, old, cur, n.withNative, apfs.CompareReplication, apfs.CompareNative)
	if err := old.Cleanup(); err != nil {
		return nil, err
	}
	if e != nil {
		return nil, e
	}
	if e = changes.JoinOwners(ctx, n.path+".owners", b.Owners); e != nil {
		return nil, e
	}
	n.native = native
	return changes, nil
}

func prepareReplication(ctx context.Context, opts BackupOptions, r *repository.Repository, h *apfs.SnapshotHandle, vol string, targets []string, parent *data.Snapshot) (*replicationBackup, error) {
	if r.Cache() == nil || vol == "" || h.VolumePath != apfs.DefaultDataVolume || opts.Host == "" {
		return nil, fmt.Errorf("missing cache or source identity")
	}
	key := computeBackupSelectionFingerprint(opts, canonicalizeFSEventsTargets(targets), targets...)
	n := &replicationBackup{path: filepath.Join(r.Cache().BaseDir(), "restic-replication-"+r.Config().ID.String()+"-"+key+".enc"), selection: replicationVersion + ":" + key, host: opts.Host, volume: vol, withNative: opts.APFSNativeDiff}
	var reason error
	if !opts.Force && parent != nil {
		n.changes, reason = n.load(ctx, r, h, parent)
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err := h.ValidateSource(ctx); err != nil {
		return nil, err
	}
	if !opts.DryRun {
		o, err := apfs.StageOwners(n.path+".owners", n.changes)
		if err != nil {
			return nil, err
		}
		n.owners = o
	}
	return n, reason
}

func (n *replicationBackup) publish(ctx context.Context, r *repository.Repository, h *apfs.SnapshotHandle, id restic.ID, files uint64) error {
	if err := h.ValidateSource(ctx); err != nil {
		return err
	}
	v, e := fsevents.GetVolumeUUID(h.VolumePath)
	if e != nil || v != n.volume || id.IsNull() {
		return fmt.Errorf("unverified replication baseline")
	}
	seal, e := n.owners.Commit(ctx, files)
	if e != nil {
		return e
	}
	state := replicationBaseline{Host: n.host, Owners: seal, Cursor: fsevents.CursorState{
		Mode: replicationVersion, BaselineVersion: fsevents.BaselineVersion, SnapshotID: id.String(), Selection: n.selection, VolumeUUID: n.volume,
		APFSSnapshotName: h.Name, APFSSnapshotUUID: h.UUID, UpdatedAt: time.Now().UTC()}}
	raw, e := json.Marshal(state)
	if e != nil {
		return e
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return r.StoreAPFSDiffBaseline(n.path, n.selection, raw)
}

// A positive from either source vetoes reuse. A failed acquisition is never
// represented by an empty set, and neither comparison may pick a new parent.
func compareGuardedPair(ctx context.Context, old, current *apfs.SnapshotHandle, withNative bool,
	stream func(context.Context, *apfs.SnapshotHandle, *apfs.SnapshotHandle) (*apfs.ReplicationChanges, error),
	native func(context.Context, *apfs.SnapshotHandle, *apfs.SnapshotHandle) (*apfs.NativeChanges, error),
) (*apfs.ReplicationChanges, *apfs.NativeChanges, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	var ids *apfs.NativeChanges
	if withNative {
		var err error
		ids, err = native(ctx, old, current)
		if err != nil {
			return nil, nil, fmt.Errorf("native comparison: %w", err)
		}
		if ids == nil {
			return nil, nil, fmt.Errorf("missing native comparison")
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	delta, err := stream(ctx, old, current)
	if err != nil {
		return nil, nil, fmt.Errorf("replication comparison: %w", err)
	}
	if delta == nil {
		return nil, nil, fmt.Errorf("missing replication comparison")
	}
	if err = ctx.Err(); err != nil {
		return nil, nil, err
	}
	return delta, ids, nil
}

func forceAPFSRead(o BackupOptions, native func(uint64) bool, rep *replicationBackup) bool {
	return (o.APFSNativeDiff && native == nil) ||
		(o.APFSReplicationDiff && (rep == nil || rep.changes == nil || rep.owners == nil ||
			rep.withNative != o.APFSNativeDiff || (o.APFSNativeDiff && rep.native == nil)))
}
