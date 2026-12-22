package archiver

import (
	"os"
	"testing"

	"github.com/restic/restic/internal/data"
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
	assertSnapshotsEqual(t, "published", repo, got, ref)
}
