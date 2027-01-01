package archiver

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/restic/restic/internal/apfs"
	"github.com/restic/restic/internal/data"
	"github.com/restic/restic/internal/fsevents"
	"github.com/restic/restic/internal/restic"
	bolt "go.etcd.io/bbolt"
)

func TestHybridIncomplete(t *testing.T) {
	good := fsevents.IPCResponse{VolumeUUID: "v", CurrentEventID: 99, HistoryDone: true}
	for _, edit := range []func(*fsevents.IPCResponse){
		func(r *fsevents.IPCResponse) { r.VolumeUUID = "" },
		func(r *fsevents.IPCResponse) { r.HistoryDone = false },
		func(r *fsevents.IPCResponse) { r.CurrentEventID = 0 },
		func(r *fsevents.IPCResponse) { r.CoverageFailure = "dropped" },
		func(r *fsevents.IPCResponse) { r.FullScanRequired = true },
	} {
		r := good
		edit(&r)
		if _, err := NewHybridChanges("/private/tmp/src", &apfs.NativeChanges{}, []uint64{}, &r); err == nil {
			t.Fatal("accepted incomplete history")
		}
	}
	for _, ids := range [][]uint64{nil, {0}, {2, 1}, {3, 3}} {
		if _, err := NewHybridChanges("/private/tmp/src", &apfs.NativeChanges{}, ids, &good); err == nil {
			t.Fatal("accepted invalid writer samples", ids)
		}
	}
	if _, err := NewHybridChanges("/private/tmp/src", nil, []uint64{}, &good); err == nil {
		t.Fatal("accepted missing native diff")
	}
}

func TestHybridAliasAndEventUnion(t *testing.T) {
	db, err := bolt.Open(filepath.Join(t.TempDir(), "index"), 0600, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	root := "/private/tmp/src"
	tree := restic.ID{9}
	parent := &data.Snapshot{Tree: &tree}
	data.TestSetSnapshotID(t, parent, restic.ID{7})
	opts := SnapshotOptions{ValidateSource: func(context.Context) error { return nil }}
	policy := IndexedPolicy{TrackAliases: true, Static: func(string) bool { return true }}
	seed, err := PrepareIndexedSession(t.Context(), db, root, opts, nil, policy)
	if err != nil {
		t.Fatal(err)
	}
	defer seed.Close()
	p := seed.p
	for _, name := range []string{"/one/alias", "/two/file"} {
		if err = p.regular(19, root+name, 42); err != nil {
			t.Fatal(err)
		}
	}
	if err = p.put(aliasesBucket, []byte(root+"/other/link"), []byte{1}); err != nil {
		t.Fatal(err)
	}
	if err = p.put(watchesBucket, []byte(root+"/fork/owner"), []byte{1}); err != nil {
		t.Fatal(err)
	}
	if err = p.put(indexState, []byte("complete"), tree[:]); err != nil {
		t.Fatal(err)
	}
	if err = p.tx.Commit(); err != nil {
		t.Fatal(err)
	}
	opts.ParentSnapshot = parent
	history := &fsevents.IPCResponse{VolumeUUID: "v", CurrentEventID: 99, HistoryDone: true, DirtyPaths: []fsevents.DirtyEntry{
		{Path: "/System/Volumes/Data/private/tmp/src/changed/É", MustScanSubDirs: true},
	}}
	policy.Hybrid, err = NewHybridChanges("/private/tmp/src", &apfs.NativeChanges{}, []uint64{19}, history)
	if err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []struct {
		policy      IndexedPolicy
		replication *apfs.ReplicationChanges
	}{
		{IndexedPolicy{Static: policy.Static, Hybrid: policy.Hybrid}, nil},
		{IndexedPolicy{Static: policy.Static, TrackAliases: true, Hybrid: &HybridChanges{}}, nil},
		{policy, &apfs.ReplicationChanges{}},
	} {
		if session, err := PrepareIndexedSession(t.Context(), db, root, opts, invalid.replication, invalid.policy); err == nil {
			session.Close()
			t.Fatal("accepted conflicting or incomplete policy")
		}
	}
	next, err := PrepareIndexedSession(t.Context(), db, root, opts, nil, policy)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	p = next.p
	for _, suffix := range []string{"/one", "/one/alias", "/two/file", "/two", "/other/link", "/fork/owner", "/changed", "/changed/e\u0301/child"} {
		if p.reuse(root+suffix, &data.Node{Type: data.NodeTypeFile}) {
			t.Fatal("reused", suffix)
		}
	}
	if !p.reuse(root+"/quiet", &data.Node{Type: data.NodeTypeDir}) {
		t.Fatal("unrelated subtree not skipped")
	}
	delete(p.marked, root+"/other/link")
	if err = p.checkIndexedPlan(t.Context()); err == nil {
		t.Fatal("lost alias escaped audit")
	}
}

func TestHybridBoundaryKeepsLeafChecks(t *testing.T) {
	const root = "/private/tmp/selection"
	replay := &fsevents.IPCResponse{VolumeUUID: "v", CurrentEventID: 99, HistoryDone: true, Mode: string(fsevents.ModeDiskHistory), DirtyPaths: []fsevents.DirtyEntry{
		{Path: root, MustScanSubDirs: true, Flags: 0x20400},
		{Path: root + "/nested/write", MustScanSubDirs: true},
	}}
	h, err := NewHybridChanges(root, &apfs.NativeChanges{}, []uint64{}, replay)
	if err != nil {
		t.Fatal(err)
	}
	p := &indexedPass{policy: &IndexedPolicy{Hybrid: h}, root: root, parent: &data.Snapshot{}}
	if p.reuse(root+"/file", &data.Node{Type: data.NodeTypeFile}) || p.reuse(root+"/nested", &data.Node{Type: data.NodeTypeDir}) || !p.reuse(root+"/untouched", &data.Node{Type: data.NodeTypeDir}) {
		t.Fatal("root metadata event lost a direct file or nested edit, or forced a full walk")
	}
}
