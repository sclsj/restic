package main

import (
	"context"
	"errors"
	"testing"

	"github.com/restic/restic/internal/apfs"
)

func TestReplicationCombinedScope(t *testing.T) {
	seen := map[string]bool{}
	for mode := 0; mode < 4; mode++ {
		o := BackupOptions{UseFsSnapshot: true, ExcludeOtherFS: true, APFSNativeDiff: mode&1 != 0, APFSReplicationDiff: mode&2 != 0}
		if err := validateNativeOptions(o); err != nil {
			t.Fatal(err)
		}
		key := computeBackupSelectionFingerprint(o, []string{"/src"})
		if key == "" || seen[key] {
			t.Fatalf("mode %d shares a baseline or resume scope", mode)
		}
		seen[key] = true
		if mode == 3 {
			o.IgnoreCtime = true
			if validateNativeOptions(o) == nil {
				t.Fatal("combined mode accepted weaker identity")
			}
		}
	}
}

func TestReplicationCombinedAcquisition(t *testing.T) {
	for _, name := range []string{"both", "stream-only", "native-error", "stream-error", "nil-native", "nil-stream", "cancel-before", "cancel-native", "cancel-stream"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			old, now := &apfs.SnapshotHandle{UUID: "A"}, &apfs.SnapshotHandle{UUID: "B"}
			seq := ""
			check := func(c context.Context, a, b *apfs.SnapshotHandle) {
				if a != old || b != now || c != ctx || c.Err() != nil {
					t.Fatal("wrong pin or canceled acquisition")
				}
			}
			native := func(c context.Context, a, b *apfs.SnapshotHandle) (*apfs.NativeChanges, error) {
				check(c, a, b)
				seq += "N"
				switch name {
				case "nil-native":
					return nil, nil
				case "native-error":
					return &apfs.NativeChanges{}, errors.New("partial native IDs")
				case "cancel-native":
					cancel()
				}
				return &apfs.NativeChanges{}, nil
			}
			stream := func(c context.Context, a, b *apfs.SnapshotHandle) (*apfs.ReplicationChanges, error) {
				check(c, a, b)
				seq += "R"
				switch name {
				case "nil-stream":
					return nil, nil
				case "stream-error":
					return &apfs.ReplicationChanges{}, errors.New("truncated stream")
				case "cancel-stream":
					cancel()
				}
				return &apfs.ReplicationChanges{}, nil
			}
			if name == "cancel-before" {
				cancel()
			}
			d, ids, err := compareGuardedPair(ctx, old, now, name != "stream-only", stream, native)
			switch name {
			case "both":
				if err != nil || ids == nil || d == nil || seq != "NR" {
					t.Fatal(seq, err)
				}
			case "stream-only":
				if err != nil || ids != nil || d == nil || seq != "R" {
					t.Fatal(seq, err)
				}
			default:
				if err == nil || d != nil || ids != nil {
					t.Fatal("partial acquisition escaped", seq, err)
				}
			}
		})
	}
}

func TestReplicationCombinedFallback(t *testing.T) {
	o := BackupOptions{APFSNativeDiff: true, APFSReplicationDiff: true}
	clean := func(uint64) bool { return false }
	ready := replicationBackup{withNative: true, native: &apfs.NativeChanges{}, owners: &apfs.OwnerIndex{}, changes: &apfs.ReplicationChanges{}}
	if forceAPFSRead(o, clean, &ready) || !forceAPFSRead(o, nil, &ready) || !forceAPFSRead(o, clean, nil) {
		t.Fatal("unexpected fallback decision")
	}
	for _, drop := range []func(*replicationBackup){
		func(r *replicationBackup) { r.native = nil },
		func(r *replicationBackup) { r.owners = nil },
		func(r *replicationBackup) { r.changes = nil },
		func(r *replicationBackup) { r.withNative = false },
	} {
		r := ready
		drop(&r)
		if !forceAPFSRead(o, clean, &r) {
			t.Fatal("incomplete result authorized reuse")
		}
	}
}
