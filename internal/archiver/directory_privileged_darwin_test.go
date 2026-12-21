//go:build darwin

package archiver

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/restic/restic/internal/apfs"
	"github.com/restic/restic/internal/data"
	"github.com/restic/restic/internal/fs"
	"github.com/restic/restic/internal/repository"
	"github.com/restic/restic/internal/restic"
)

type stopBeforePublication struct{ *repository.Repository }

var errTestPublication = errors.New("injected snapshot publication failure")

func (r stopBeforePublication) SaveUnpacked(ctx context.Context, kind restic.WriteableFileType, buf []byte) (restic.ID, error) {
	if kind == restic.WriteableSnapshotFile {
		return restic.ID{}, errTestPublication
	}
	return r.Repository.SaveUnpacked(ctx, kind, buf)
}

// This gated fixture mounts only its own snapshot on an ephemeral runner.
func TestPrivilegedDirectoryResume(t *testing.T) {
	if os.Getenv("RESTIC_TEST_PRIVILEGED_APFS") != "1" {
		t.Skip("privileged APFS fixture")
	}
	if os.Geteuid() != 0 {
		t.Fatal("requires root")
	}
	dir, err := os.MkdirTemp("/private/tmp", "restic-directory-resume-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	t.Chdir(dir)
	if err = os.MkdirAll("src/nested", 0700); err != nil {
		t.Fatal(err)
	}
	const name = "src/nested/file"
	if err = os.WriteFile(name, []byte("pinned"), 0600); err != nil {
		t.Fatal(err)
	}
	repo := repository.TestRepository(t)
	cfg := apfs.SnapshotConfig{VolumePath: apfs.DefaultDataVolume}
	ctx := t.Context()
	header := ResumeHeader{RepoID: repo.Config().ID.String(), Selection: "fixture", VolumePath: cfg.VolumePath}
	path := filepath.Join(dir, "job.wal")
	run := func(resume bool) {
		t.Helper()
		h, err := apfs.CreateOrResumeSnapshot(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := h.Cleanup(); err != nil {
				t.Error(err)
			}
		}()
		op := OpenResumeJournal
		if resume {
			op = OpenExistingResumeJournal
		}
		j, ok, err := op(path, header)
		if err != nil || ok != resume {
			t.Fatalf("open: %v %v", ok, err)
		}
		defer func() {
			if err := j.FlushAndKeep(); err != nil {
				t.Error(err)
			}
		}()
		if !resume {
			cfg.ExistingName, cfg.ExistingUUID = h.Name, h.UUID
			if err = j.SetAPFSSnapshotIdentity(h.Name, h.UUID); err != nil {
				t.Fatal(err)
			}
		}
		if err = j.BindSnapshot(h.Name, h.UUID, h.DeviceID()); err != nil {
			t.Fatal(err)
		}
		if err = j.EnableDirectoryCheckpoints(repo.Key(), resume); err != nil {
			t.Fatal(err)
		}
		spy := &spyFS{FS: apfs.NewSnapshotFS(fs.NewLocal(), h)}
		var sink archiverRepo = repo
		if !resume {
			sink = stopBeforePublication{repo}
		}
		snap, id, summary, err := New(sink, spy, Options{ResumeJournal: j}).Snapshot(ctx, []string{"src"}, SnapshotOptions{Time: time.Now()})
		if !resume {
			if !errors.Is(err, errTestPublication) || !id.IsNull() {
				t.Fatalf("missing injected failure: %v", err)
			}
			return
		}
		if err != nil || id.IsNull() || summary.Files.Unchanged != 1 || spy.countPrefix("src/nested") != 0 {
			t.Fatalf("resume: %v %+v %v", err, summary, spy.opened)
		}
		nodes := make(map[string]*data.Node)
		collectTreeFiles(t, repo, *snap.Tree, "", nodes)
		f := nodes["/"+name]
		if f == nil || len(f.Content) != 1 {
			t.Fatal("missing recovered file")
		}
		content, err := repo.LoadBlob(ctx, restic.BlobHandle{Type: restic.DataBlob, ID: f.Content[0]}, nil)
		if err != nil || string(content) != "pinned" {
			t.Fatalf("wrong file after resume: %v %q", err, content)
		}
	}
	run(false)
	if err := os.WriteFile(name, []byte("live edited"), 0600); err != nil {
		t.Fatal(err)
	}
	run(true)
}
