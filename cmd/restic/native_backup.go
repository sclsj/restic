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

const nativeVersion = "native-apfs-v1"

func validateNativeOptions(opts BackupOptions) error {
	if !opts.UseFsSnapshot || !opts.ExcludeOtherFS || opts.UseFSEvents || opts.APFSSnapshotDiff || opts.Stdin || opts.StdinCommand || opts.IgnoreInode || opts.IgnoreCtime || opts.WithAtime || len(opts.ExcludeIfPresent) > 0 || (opts.APFSSnapshotVolume != "" && opts.APFSSnapshotVolume != apfs.DefaultDataVolume) {
		return fmt.Errorf("--apfs-native-diff requires --use-fs-snapshot --one-file-system with strict identity checks on Data, without --use-fsevents, --apfs-snapshot-diff, --with-atime or custom --exclude-if-present")
	}
	return nil
}

type nativeBaseline struct {
	Host string
	XID  uint64
	Data fsevents.DataBaseline
}

func (b nativeBaseline) matches(parent *data.Snapshot, host, selection, volume string, current *apfs.SnapshotHandle, xid uint64) bool {
	if parent == nil || parent.ID() == nil || parent.ID().IsNull() || parent.Tree == nil || parent.Tree.IsNull() || host == "" || host != parent.Hostname || host != b.Host || len(parent.Paths) != 1 || parent.Paths[0] != apfs.DefaultDataVolume {
		return false
	}
	c := b.Data.Cursor
	return c.Mode == nativeVersion && b.Data.Recheck != nil && b.XID != 0 && b.XID < xid && c.APFSSnapshotUUID != current.UUID && apfs.SnapshotDiffBaselineMatches(c, parent.ID().String(), selection, volume)
}

type nativeBackup struct {
	path, selection, volume, host string
	xid                           uint64
	index                         *fsevents.DirtyPathIndex
	walk                          map[uint64]struct{}
	description                   string
}

func prepareNativeBackup(ctx context.Context, opts BackupOptions, repo *repository.Repository, current *apfs.SnapshotHandle, volume string, targets []string, parent *data.Snapshot) (*nativeBackup, *fsevents.DataCoverage, error) {
	if repo.Cache() == nil || volume == "" || current.VolumePath != apfs.DefaultDataVolume || opts.Host == "" {
		return nil, nil, fmt.Errorf("missing cache or Data identity")
	}
	coverage, err := fsevents.InspectDataVolume()
	if err != nil {
		return nil, nil, err
	}
	if !coverage.Unchanged(volume) {
		return nil, nil, fmt.Errorf("unverified Data mount coverage")
	}
	xid, err := apfs.NativeXID(ctx, current)
	if err != nil {
		return nil, nil, err
	}
	selection := computeBackupSelectionFingerprint(opts, targets, targets...)
	n := &nativeBackup{
		path:        filepath.Join(repo.Cache().BaseDir(), "restic-native-"+repo.Config().ID.String()+"-"+selection+".enc"),
		selection:   nativeVersion + ":" + selection,
		volume:      volume,
		host:        opts.Host,
		xid:         xid,
		description: "full read to establish a native baseline",
	}
	if opts.Force || parent == nil {
		return n, coverage, nil
	}
	var base nativeBaseline
	raw := repo.LoadDataBaseline(n.path, n.selection)
	if json.Unmarshal(raw, &base) != nil || !base.matches(parent, n.host, n.selection, volume, current, xid) {
		return n, coverage, nil
	}
	c := base.Data.Cursor
	old, err := apfs.CreateOrResumeSnapshot(ctx, apfs.SnapshotConfig{VolumePath: current.VolumePath, ExistingName: c.APFSSnapshotName, ExistingUUID: c.APFSSnapshotUUID, PreserveExistingMount: true})
	if err != nil {
		return n, coverage, err
	}
	plan, err := apfs.CompareNative(ctx, old, current, base.XID, xid, opts.ExcludeCaches)
	cleanupErr := old.Cleanup()
	if err != nil {
		return n, coverage, err
	}
	if cleanupErr != nil {
		return nil, nil, cleanupErr
	}
	if !coverage.Unchanged(volume) {
		return nil, nil, fmt.Errorf("Data mount coverage changed during native comparison")
	}
	now, err := coverage.Baseline(fsevents.CursorState{}, fsevents.DataBaseline{})
	if err != nil {
		return nil, nil, err
	}
	if err = n.apply(plan, base.Data, now); err != nil {
		return nil, nil, err
	}
	return n, coverage, nil
}

// Only a complete enumeration may choose either mode. Unknown paths never
// authorize subtree reuse. A full walk still checks every changed inode.
func (n *nativeBackup) apply(plan *apfs.NativePlan, previous, current fsevents.DataBaseline) error {
	s := plan.Stats
	if s.Unresolved != 0 {
		if len(plan.WalkIDs) == 0 || len(plan.WalkIDs) != s.Added+s.Modified+s.Deleted {
			return fmt.Errorf("incomplete native object set")
		}
		n.walk = plan.WalkIDs
		n.description = fmt.Sprintf("walking all directories, %d changed IDs (%d unresolved)", len(n.walk), s.Unresolved)
		return nil
	}
	entries := plan.Entries
	for _, deps := range []map[string]bool{previous.Recheck, current.Recheck} {
		if deps == nil {
			return fmt.Errorf("missing native selection dependencies")
		}
		for p, deep := range deps {
			if !filepath.IsAbs(p) || filepath.Clean(p) != p {
				return fmt.Errorf("invalid native dependency")
			}
			entries = append(entries, fsevents.DirtyEntry{Path: p, MustScanSubDirs: deep})
		}
	}
	n.index = fsevents.NewDirtyPathIndex(entries)
	n.description = fmt.Sprintf("native directory reuse, %d changed IDs, %d dirty paths before selection rechecks", s.Added+s.Modified+s.Deleted, s.Paths)
	return nil
}

func (n *nativeBackup) publish(ctx context.Context, repo *repository.Repository, h *apfs.SnapshotHandle, coverage *fsevents.DataCoverage, published restic.ID) error {
	if published.IsNull() || coverage == nil || !coverage.Unchanged(n.volume) {
		return fmt.Errorf("unverified native publication")
	}
	xid, err := apfs.NativeXID(ctx, h)
	if err != nil {
		return err
	}
	if xid != n.xid {
		return fmt.Errorf("source snapshot changed")
	}
	state := fsevents.CursorState{Mode: nativeVersion, BaselineVersion: fsevents.BaselineVersion, SnapshotID: published.String(), Selection: n.selection, VolumeUUID: n.volume, APFSSnapshotName: h.Name, APFSSnapshotUUID: h.UUID, UpdatedAt: time.Now().UTC()}
	deps, err := coverage.Baseline(state, fsevents.DataBaseline{})
	if err != nil {
		return err
	}
	raw, err := json.Marshal(nativeBaseline{Host: n.host, XID: n.xid, Data: deps})
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return repo.StoreDataBaseline(n.path, n.selection, raw)
}
