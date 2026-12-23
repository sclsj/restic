//go:build darwin && arm64 && cgo && mapcoverage

package archiver

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/restic/restic/internal/apfs"
	"github.com/restic/restic/internal/fsevents"
)

// This research control visits every frozen regular file independently of native IDs, process samples and replay. Only the newer snapshot supplies archived bytes.
func probeGenerationSweep(t *testing.T, b *apfs.SnapshotHandle, plan *apfs.NativePlan) Options {
	t.Helper()
	root, err := filepath.Abs("src")
	workloadOK(t, err)
	frozen := b.ResolveSnapshotPath(root)
	var liveRoot syscall.Stat_t
	workloadOK(t, syscall.Lstat(root, &liveRoot))
	check := func(path, live string) (uint64, string) {
		dev, id, gen, ok := apfs.ProbeIdentity(path)
		if !ok || dev != uint32(b.DeviceID()) {
			t.Fatalf("bad frozen identity %q", path)
		}
		ld, li, lg, valid := apfs.ProbeIdentity(live)
		switch {
		case !valid:
			return id, "unknown"
		case ld != uint32(liveRoot.Dev) || li != id:
			return id, "replaced"
		case gen == 0 || lg == 0:
			return id, "zero"
		case gen != lg:
			return id, "advanced"
		default:
			return id, "same"
		}
	}
	for _, tc := range []struct{ file, want string }{{"unchanged", "same"}, {"replaced", "replaced"}, {"overwritten", "advanced"}, {"deleted", "unknown"}, {"renamed", "unknown"}} {
		live := filepath.Join(filepath.Dir(root), "identity", tc.file)
		path := b.ResolveSnapshotPath(live)
		id, reason := check(path, live)
		var st syscall.Stat_t
		workloadOK(t, syscall.Lstat(path, &st))
		if id != st.Ino || reason != tc.want {
			t.Fatalf("identity control %s has valid_id=%t reason=%s", tc.file, id == st.Ino, reason)
		}
	}
	fmt.Println("MODE identity_controls=pass unchanged=1 missing=2 replaced=1 advanced=1")
	start := time.Now()
	opts := Options{}
	entries := slices.Clone(plan.Entries)
	if plan.WalkIDs != nil {
		opts.NativeWalkIDs = make(map[uint64]struct{}, len(plan.WalkIDs))
		for id := range plan.WalkIDs {
			opts.NativeWalkIDs[id] = struct{}{}
		}
	}
	reasons := map[string]int{}
	files := 0
	err = filepath.WalkDir(frozen, func(p string, d os.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("unexpected type at %s", p)
		}
		if e := t.Context().Err(); e != nil {
			return e
		}
		live := root + p[len(frozen):]
		id, reason := check(p, live)
		files++
		reasons[reason]++
		if reason != "same" {
			if opts.NativeWalkIDs != nil {
				opts.NativeWalkIDs[id] = struct{}{}
			} else {
				entries = append(entries, fsevents.DirtyEntry{Path: live})
			}
		}
		return nil
	})
	workloadOK(t, err)
	if opts.NativeWalkIDs == nil {
		opts.FSEventsDirtyIndex = fsevents.NewDirtyPathIndex(entries)
	}
	fmt.Printf("MODE sweep_ms=%.3f files=%d reasons=%v walk=%t\n", float64(time.Since(start))/1e6, files, reasons, opts.NativeWalkIDs != nil)
	return opts
}
