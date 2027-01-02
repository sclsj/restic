package archiver

import (
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"github.com/restic/restic/internal/data"
	"github.com/restic/restic/internal/fs"
	bolt "go.etcd.io/bbolt"
)

func TestIndexedSiblingPolicyAndWatchShape(t *testing.T) {
	db, err := bolt.Open(filepath.Join(t.TempDir(), "working"), 0600, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	dir := t.TempDir()
	local := fs.NewLocal()
	policy := IndexedPolicy{Markers: []string{".marker:SKIP"}, Static: func(string) bool { return true }}
	const root = "/Volumes/Lab/src"
	opts := SnapshotOptions{ValidateSource: func(context.Context) error { return nil }}
	s, err := PrepareIndexedSession(context.Background(), db, root, opts, nil, policy)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p := s.p
	p.parent = &data.Snapshot{}
	n := &data.Node{Type: data.NodeTypeFile}
	if err := p.checkMarkers(local, root, dir); err != nil || !p.reuse(root+"/child", n) {
		t.Fatal("unrelated sibling blocked", err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".marker"), []byte("KEEP"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := p.checkMarkers(local, root, dir); err != nil || p.reuse(root+"/child", n) {
		t.Fatal("reused without checking marker policy", err)
	}
	if !validWatch(p.tx.Bucket(watchesBucket).Get([]byte(root))) {
		t.Fatal("missing marker watch")
	}
	if !p.reuse(root+"/other/child", n) {
		t.Fatal("unrelated directory blocked")
	}
	receipt := make([]byte, forkReceiptSize)
	receipt[0] = 2
	if validWatch(receipt) {
		t.Fatal("zero inode accepted")
	}
	binary.BigEndian.PutUint64(receipt[1:], 42)
	if !validWatch(receipt) || validWatch(receipt[1:]) || validWatch(append(receipt, 1)) {
		t.Fatal("invalid resource fork receipt validation")
	}
}
