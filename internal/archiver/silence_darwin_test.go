package archiver

import (
	"os"
	"testing"

	"github.com/restic/restic/internal/data"
	"github.com/restic/restic/internal/fs"
	"github.com/restic/restic/internal/repository"
	"github.com/restic/restic/internal/restic"
)

func TestSilencePublishedOracle(t *testing.T) {
	if os.Getenv("SILENCE_REF") == "" {
		t.Skip("hosted comparison only")
	}
	repo, _ := repository.TestOpenLocal(t, "repo")
	defer repo.Close()
	workloadOK(t, repo.LoadIndex(t.Context(), restic.NoopTerminalCounterFactory))
	load := func(key string) *data.Snapshot {
		id, err := restic.ParseID(os.Getenv(key))
		workloadOK(t, err)
		sn, err := data.LoadSnapshot(t.Context(), repo, id)
		workloadOK(t, err)
		return sn
	}
	got, ref := load("SILENCE_GOT"), load("SILENCE_REF")
	t.Log("oracle ready")
	t.Run("blobs", func(t *testing.T) { assertSnapshotsEqual(t, "published", repo, got, ref) })
	t.Run("logical", func(t *testing.T) { assertLogicalSnapshotEqual(t, repo, got, ref) })
}

// Exercise each comparator on a single difference without a content mismatch
// that would otherwise mask metadata and hard-link blind spots.
func TestSilenceOracleControls(t *testing.T) {
	if os.Getenv("SILENCE_CONTROLS") != "1" {
		t.Skip("synthetic hosted controls")
	}
	t.Chdir(t.TempDir())
	repo := repository.TestRepository(t)
	workloadOK(t, os.Mkdir("src", 0700))
	for _, p := range []string{"a", "c"} {
		workloadOK(t, os.WriteFile("src/"+p, []byte("same"), 0600))
	}
	workloadOK(t, os.Link("src/a", "src/b"))
	workloadOK(t, os.Link("src/c", "src/d"))
	publish := func() *data.Snapshot {
		_, id, _, err := New(repo, fs.NewLocal(), Options{ForceReadFiles: true}).Snapshot(
			t.Context(), []string{"src"}, SnapshotOptions{})
		workloadOK(t, err)
		sn, err := data.LoadSnapshot(t.Context(), repo, id)
		workloadOK(t, err)
		return sn
	}
	original := publish()
	workloadOK(t, os.Chmod("src/a", 0644))
	mode := publish()
	workloadOK(t, os.Chmod("src/a", 0600))
	beforeLinks := publish()
	workloadOK(t, os.Remove("src/b"))
	workloadOK(t, os.Remove("src/d"))
	workloadOK(t, os.Link("src/c", "src/b"))
	workloadOK(t, os.Link("src/a", "src/d"))
	links := publish()
	for _, tc := range []struct {
		name      string
		got, want *data.Snapshot
	}{{"mode", mode, original}, {"links", links, beforeLinks}} {
		if *tc.got.Tree == *tc.want.Tree {
			t.Fatal("control did not change tree", tc.name)
		}
		t.Run(tc.name, func(t *testing.T) {
			t.Run("blobs", func(t *testing.T) { assertSnapshotsEqual(t, tc.name, repo, tc.got, tc.want) })
			t.Run("logical", func(t *testing.T) { assertLogicalSnapshotEqual(t, repo, tc.got, tc.want) })
		})
	}
}
