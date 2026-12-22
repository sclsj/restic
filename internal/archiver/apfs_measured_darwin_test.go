//go:build darwin

package archiver

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/restic/restic/internal/apfs"
	"github.com/restic/restic/internal/backend/cache"
	"github.com/restic/restic/internal/backend/local"
	"github.com/restic/restic/internal/data"
	"github.com/restic/restic/internal/fsevents"
	"github.com/restic/restic/internal/repository"
	"github.com/restic/restic/internal/restic"
)

// Run in a fresh process for each sample. The driver owns an isolated
// working directory, one immutable source per phase and forked repositories.
func TestAPFSMeasuredProfile(t *testing.T) {
	mode := os.Getenv("RESTIC_MEASURED_MODE")
	if mode == "" || os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted measured profile")
	}
	phase := os.Getenv("RESTIC_MEASURED_PHASE")
	cfg := local.Config{Path: "state/repo", Connections: 2}
	b := &workloadBackend{root: "state"}
	var r *repository.Repository
	var parent *data.Snapshot
	var err error
	if mode == "seed" {
		b.Backend, err = local.Create(t.Context(), cfg, t.Logf)
		workloadOK(t, err)
		r, _ = repository.TestRepositoryWithBackend(t, b, 2, repository.Options{})
	} else {
		b.Backend, err = local.Open(t.Context(), cfg, t.Logf)
		workloadOK(t, err)
		r = repository.TestOpenBackend(t, b)
		workloadOK(t, r.LoadIndex(t.Context(), restic.NoopTerminalCounterFactory))
		id, err := restic.ParseID(os.Getenv("RESTIC_MEASURED_PARENT"))
		workloadOK(t, err)
		parent, err = data.LoadSnapshot(t.Context(), r, id)
		workloadOK(t, err)
	}
	defer func() { workloadOK(t, r.Close()) }()
	if mode == "check" {
		repository.TestCheckRepo(t, r)
		t.Logf("MEASURED_CHECK tree=%s", parent.Tree.String())
		return
	}
	base, err := filepath.Abs("state/cache")
	workloadOK(t, err)
	c, err := cache.New(r.Config().ID.String(), base)
	workloadOK(t, err)
	r.UseCache(c, t.Logf)
	opts := Options{APFSSparse: true, APFSCloneCache: apfs.NewCloneExtentCache()}
	opts.APFSCloneCache.SnapshotDevice = workloadDevice(t)
	switch mode {
	case "seed", "walk":
	case "forced":
		opts.ForceReadFiles = true
	case "precise", "summaries", "coarse":
		if mode != "precise" {
			workloadOK(t, r.EnableBackupTreeCache())
			defer r.CloseBackupTreeCache()
			opts.ReferenceCache, err = OpenReferenceCache(base, r.Config(), r.Key(), r)
			workloadOK(t, err)
			if opts.ReferenceCache == nil {
				t.Fatal("missing reference cache")
			}
		}
		var entries []fsevents.DirtyEntry
		if phase != "warm" && phase != "quiet" {
			name := "precise"
			if mode == "coarse" {
				name = "coarse"
			}
			f, err := os.Open(name + ".txt")
			workloadOK(t, err)
			scanner := bufio.NewScanner(f)
			for scanner.Scan() {
				flag, path, ok := strings.Cut(scanner.Text(), "\t")
				if !ok || (flag != "0" && flag != "1") || !filepath.IsLocal(path) {
					t.Fatal("invalid fixture event")
				}
				abs, err := filepath.Abs(path)
				workloadOK(t, err)
				entries = append(entries, fsevents.DirtyEntry{Path: abs, MustScanSubDirs: flag == "1"})
			}
			workloadOK(t, scanner.Err())
			workloadOK(t, f.Close())
			if len(entries) == 0 {
				t.Fatal("missing changes")
			}
		}
		start := time.Now()
		opts.FSEventsDirtyIndex = fsevents.NewDirtyPathIndex(entries)
		t.Logf("MEASURED_INDEX events=%d build_ms=%.3f", len(entries), time.Since(start).Seconds()*1000)
	default:
		t.Fatal("unknown profile strategy")
	}
	snap, sum := workloadRun(t, r, b, parent, opts, mode, phase)
	if opts.ReferenceCache != nil {
		workloadOK(t, opts.ReferenceCache.Close())
	}
	if phase == "warm" || phase == "quiet" {
		if *snap.Tree != *parent.Tree || sum.DataBlobs != 0 {
			t.Fatal("quiet source changed")
		}
	}
	if mode == "forced" {
		// Independent source reads and chunk hashes are outside the timer.
		verifyWorkload(t, r, snap, sum)
		repository.TestCheckRepo(t, r)
	}
	t.Logf("MEASURED_ROOT id=%s tree=%s files=%d", snap.ID().String(), snap.Tree.String(), sum.Files.New+sum.Files.Changed+sum.Files.Unchanged)
}
