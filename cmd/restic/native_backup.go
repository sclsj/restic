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

const nativeVersion = "native-id-walk-v2"

func validateNativeOptions(o BackupOptions) error {
	if !o.UseFsSnapshot || !o.ExcludeOtherFS || o.Stdin || o.StdinCommand || o.WithAtime || o.IgnoreCtime || o.IgnoreInode || o.UseFSEvents || o.FSEventsBootstrap || o.FSEventsBootstrapWAL != "" || o.APFSSnapshotDiff || (o.APFSSnapshotVolume != "" && o.APFSSnapshotVolume != apfs.DefaultDataVolume) {
		return fmt.Errorf("--apfs-native-diff requires --use-fs-snapshot --one-file-system and strict identity checks on the Data volume, without FSEvents, bootstrap, stdin, --with-atime or --apfs-snapshot-diff")
	}
	return nil
}

type nativeBaseline struct {
	Host   string
	Cursor fsevents.CursorState
}

func (b nativeBaseline) matches(parent *data.Snapshot, host, selection, volume string, current *apfs.SnapshotHandle) bool {
	return parent != nil && parent.ID() != nil && !parent.ID().IsNull() && parent.Tree != nil && !parent.Tree.IsNull() &&
		host != "" && parent.Hostname == host && b.Host == host && b.Cursor.Mode == nativeVersion && b.Cursor.APFSSnapshotUUID != current.UUID &&
		apfs.SnapshotDiffBaselineMatches(b.Cursor, parent.ID().String(), selection, volume)
}

type nativeBackup struct {
	path, selection, host, volume string
}

// A nil plan requires reading every selected file. A failed comparison can still seed a fresh baseline after a complete reread.
func prepareNativeBackup(ctx context.Context, opts BackupOptions, repo *repository.Repository, current *apfs.SnapshotHandle, volume string, targets []string, parent *data.Snapshot) (*nativeBackup, *apfs.NativeChanges, error) {
	if repo.Cache() == nil || volume == "" || current.VolumePath != apfs.DefaultDataVolume || opts.Host == "" {
		return nil, nil, fmt.Errorf("missing cache, host or Data volume identity")
	}
	selection := computeBackupSelectionFingerprint(opts, canonicalizeFSEventsTargets(targets), targets...)
	n := &nativeBackup{path: filepath.Join(repo.Cache().BaseDir(), "restic-native-"+repo.Config().ID.String()+"-"+selection+".enc"), selection: nativeVersion + ":" + selection, host: opts.Host, volume: volume}
	if opts.Force || parent == nil {
		return n, nil, nil
	}
	var base nativeBaseline
	raw := repo.LoadAPFSDiffBaseline(n.path, n.selection)
	if json.Unmarshal(raw, &base) != nil || !base.matches(parent, n.host, n.selection, n.volume, current) {
		return n, nil, nil
	}
	old, err := apfs.CreateOrResumeSnapshot(ctx, apfs.SnapshotConfig{VolumePath: current.VolumePath, ExistingName: base.Cursor.APFSSnapshotName, ExistingUUID: base.Cursor.APFSSnapshotUUID, BorrowExisting: true})
	if err != nil {
		return n, nil, err
	}
	changes, compareErr := apfs.CompareNative(ctx, old, current)
	if err := old.Cleanup(); err != nil {
		return n, nil, fmt.Errorf("release previous APFS view: %w", err)
	}
	if compareErr != nil {
		return n, nil, compareErr
	}
	return n, changes, nil
}

func (n *nativeBackup) publish(ctx context.Context, repo *repository.Repository, h *apfs.SnapshotHandle, id restic.ID) error {
	if err := h.ValidateSource(ctx); err != nil {
		return err
	}
	volume, err := fsevents.GetVolumeUUID(h.VolumePath)
	if err != nil || volume != n.volume || id.IsNull() {
		return fmt.Errorf("unverified native baseline")
	}
	state := nativeBaseline{Host: n.host, Cursor: fsevents.CursorState{Mode: nativeVersion, BaselineVersion: fsevents.BaselineVersion, SnapshotID: id.String(), Selection: n.selection, VolumeUUID: n.volume, APFSSnapshotName: h.Name, APFSSnapshotUUID: h.UUID, UpdatedAt: time.Now().UTC()}}
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	return repo.StoreAPFSDiffBaseline(n.path, n.selection, raw)
}
