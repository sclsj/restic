package archiver

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/restic/restic/internal/fs"
	"github.com/restic/restic/internal/repository"
	"github.com/restic/restic/internal/restic"
)

func TestSourceLossBlocksPublication(t *testing.T) {
	ctx := t.Context()
	// Only the file belongs to the control. The hosted runner changes
	// metadata on shared ancestors of an absolute temporary path.
	t.Chdir(t.TempDir())
	repo := repository.TestRepository(t)
	file := "file"
	if err := os.WriteFile(file, []byte("seed"), 0600); err != nil {
		t.Fatal(err)
	}
	opts := SnapshotOptions{Time: time.Now()}
	seed, first, _, err := New(repo, fs.NewLocal(), Options{}).Snapshot(ctx, []string{file}, opts)
	if err != nil || first.IsNull() {
		t.Fatalf("seed: %v", err)
	}
	opts.ParentSnapshot = seed
	opts.SkipIfUnchanged = true
	_, id, summary, err := New(repo, fs.NewLocal(), Options{}).Snapshot(ctx, []string{file}, opts)
	if err != nil || !id.IsNull() || summary == nil {
		t.Fatalf("unchanged control: %v %v", id, err)
	}
	lost := errors.New("simulated loss after traversal")
	for _, changed := range []bool{false, true} {
		if changed {
			if err := os.WriteFile(file, []byte("different length"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		checks := 0
		opts.ValidateSource = func(context.Context) error {
			checks++
			return lost
		}
		snap, id, summary, err := New(repo, fs.NewLocal(), Options{}).Snapshot(ctx, []string{file}, opts)
		if checks != 1 || !errors.Is(err, lost) || snap != nil || !id.IsNull() || summary != nil {
			t.Fatalf("changed=%t checks=%d id=%v err=%v", changed, checks, id, err)
		}
	}
	count := 0
	err = repo.List(ctx, restic.SnapshotFile, func(id restic.ID, _ int64) error {
		count++
		if id != first {
			t.Errorf("published a snapshot after source loss: %v", id)
		}
		return nil
	})
	if err != nil || count != 1 {
		t.Fatalf("snapshot listing: count=%d err=%v", count, err)
	}
}
