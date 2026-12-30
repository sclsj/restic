"""Hosted control build only. The indexed executable remains byte-for-byte signed."""
from pathlib import Path
import os
assert os.environ['RUNNER_ENVIRONMENT']=='github-hosted' and __debug__
p=Path("cmd/restic/cmd_backup.go")
s=p.read_text()
def change(old,new):
    global s
    assert s.count(old)==1,old
    s=s.replace(old,new)
# This is a fresh backup, with a pinned source instead of a new capture.
# Do not set resumeSnapName. Doing so disables the native comparison.
change("ExistingName:    resumeSnapName,", 'ExistingName:    os.Getenv("PAIR_NAME"),')
change("ExistingUUID:    resumeSnapUUID,", 'ExistingUUID:    os.Getenv("PAIR_UUID"), BorrowExisting: true,')
change("var native *nativeBackup",'''if apfsHandle == nil || apfsHandle.Name != os.Getenv("PAIR_NAME") || apfsHandle.UUID != os.Getenv("PAIR_UUID") ||
        opts.APFSIndexed || opts.Resume || resumeSnapName != "" || resumeSnapUUID != "" || opts.APFSSnapshotVolume != apfs.DefaultDataVolume {
        return fmt.Errorf("unbound benchmark control")
    }
    fmt.Println("PINNED_CONTROL", apfsHandle.Name, apfsHandle.UUID)
    if os.Getenv("PAIR_RECORD") == "yes" {
        // The real indexed seed supplied this authenticated snapshot ID and
        // source UUID. Initialize the native method's sidecar on the same
        // parent before cloning the repository. Never save a new snapshot.
        if !opts.APFSNativeDiff || parentSnapshot == nil || parentSnapshot.ID() == nil ||
            parentSnapshot.ID().String() != os.Getenv("PAIR_BASE") || parentSnapshot.Tree == nil ||
            parentSnapshot.Tree.String() != os.Getenv("PAIR_TREE") || parentSnapshot.Hostname != opts.Host ||
            len(targets) != 1 || len(parentSnapshot.Paths) != 1 || parentSnapshot.Paths[0] != targets[0] {
            return fmt.Errorf("unbound seed")
        }
        n, _, e := prepareNativeBackup(ctx, opts, repo, apfsHandle, apfsCursorVolumeUUID, targets, nil)
        if e != nil {return e}
        if e = n.publish(ctx, repo, apfsHandle, *parentSnapshot.ID()); e != nil {return e}
        fmt.Println("BASELINE_BOUND", parentSnapshot.ID().String(), apfsHandle.UUID)
        return nil
    }
    var native *nativeBackup''')
p.write_text(s)
