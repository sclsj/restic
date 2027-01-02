package archiver

import (
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"testing"

	"github.com/restic/restic/internal/data"
	bolt "go.etcd.io/bbolt"
)

func TestIndexedWatchReachability(t *testing.T) {
	total := 2*indexBatchWrites + 1
	if os.Getenv("RUNNER_ENVIRONMENT") == "github-hosted" && os.Getenv("INDEX_WATCH_SCALE") == "yes" {
		total = 2100000
	}
	db, err := bolt.Open(filepath.Join(t.TempDir(), "watch.db"), 0600, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tx, err := db.Begin(true)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	p, err := prepareIndexed(ctx, tx, "/src", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if p.tx != nil {
			_ = p.tx.Rollback()
		}
	}()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	name := func(i int) string { return fmt.Sprintf("/src/branch/folder%07d/w%08d", i/16, i) }
	for i := 0; i < total; i++ {
		check(p.watchExcluded(name(i)))
	}
	const fork, dirty, dir = "/src/q/fork", "/src/marked", "/src/watched-dir"
	for _, key := range []string{fork, dirty} {
		v := make([]byte, forkReceiptSize)
		v[0] = 2
		binary.BigEndian.PutUint64(v[1:], 42)
		check(p.put(watchesBucket, []byte(key), v))
	}
	check(p.watchExcluded(dir))
	check(p.watchExcluded(p.root))
	check(p.tx.Commit())
	p.tx, err = db.Begin(true)
	check(err)
	p.parent = &data.Snapshot{}
	p.policy = &IndexedPolicy{ForkMatches: func(k string, _ uint64, _ [32]byte) bool { return k == fork || k == dirty }}
	p.marked[dirty] = true
	mark := func(k string) error {
		for ; k != "/" && !p.marked[k]; k = path.Dir(k) {
			p.marked[k] = true
		}
		return nil
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if p.planWatches(cancelled, mark) == nil {
		t.Fatal("ignored cancellation")
	}
	check(p.planWatches(ctx, mark))
	verify := func() error { return p.checkWatchCoverage(ctx, p.tx.Bucket(watchesBucket)) }
	check(verify())
	if len(p.marked) != (total+15)/16+3 || p.watches != total+4 || len(p.checkedForks) != 1 {
		t.Fatalf("unexpected plan %d %d %d", len(p.marked), p.watches, len(p.checkedForks))
	}
	leaf := &data.Node{Type: data.NodeTypeFile}
	directory := &data.Node{Type: data.NodeTypeDir}
	if p.reuse(dir, directory) || p.reuse(dirty, leaf) || !p.reuse(fork, leaf) || !p.reuse(name(0)+"x", leaf) || p.reuse("/src/branch", directory) {
		t.Fatal("directory, fork or direct obligation changed")
	}
	for i := 0; i < total; i++ {
		if p.reuse(name(i), leaf) || p.reuse(path.Dir(name(i)), directory) {
			t.Fatal("lost watch", i)
		}
	}
	delete(p.marked, path.Dir(name(0)))
	if verify() == nil {
		t.Fatal("accepted missing parent")
	}
	check(mark(path.Dir(name(0))))
	check(p.watchExcluded(fork))
	if verify() == nil || p.reuse(fork, leaf) {
		t.Fatal("accepted replaced fork receipt")
	}
	delete(p.checkedForks, fork)
	check(mark(path.Dir(fork)))
	check(verify())
	check(p.tx.Bucket(watchesBucket).Delete([]byte(name(0))))
	if verify() == nil {
		t.Fatal("accepted missing watch")
	}
	check(p.watchExcluded(name(0)))
	check(verify())
	// Roll the transaction while archiving. Watch lookups must use the new transaction.
	p.batchWrites = indexBatchWrites
	check(p.regular(501, "/src/new", 502))
	if p.reuse(name(total-1), leaf) || !p.reuse("/src/quiet", leaf) {
		t.Fatal("stale transaction")
	}
	check(p.tx.DeleteBucket(watchesBucket))
	if p.reuse("/src/quiet", leaf) {
		t.Fatal("missing bucket allowed reuse")
	}
	t.Logf("verified %d watched leaves and their parent directories", total)
}
