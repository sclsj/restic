//go:build (darwin || linux) && (amd64 || arm64)

package archiver

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/restic/restic/internal/data"
	"github.com/restic/restic/internal/fs"
	"github.com/restic/restic/internal/repository"
	"github.com/restic/restic/internal/repository/crypto"
	"github.com/restic/restic/internal/restic"
)

func directoryJournal(t *testing.T, path string, key *crypto.Key, existing bool, device uint64) *ResumeJournal {
	t.Helper()
	op := OpenResumeJournal
	if existing {
		op = OpenExistingResumeJournal
	}
	j, ok, err := op(path, ResumeHeader{RepoID: "fixture", Selection: "same", VolumePath: "/src"})
	if err != nil || existing != ok {
		t.Fatalf("open %v: %v, %v", existing, ok, err)
	}
	t.Cleanup(func() { _ = j.FlushAndKeep() })
	if !ok {
		if err = j.SetAPFSSnapshotIdentity("test", testSnapshotUUID); err != nil {
			t.Fatal(err)
		}
		if err = j.SetFSEventsBoundary(123, "volume"); err != nil {
			t.Fatal(err)
		}
	}
	if err = j.BindSnapshot("test", testSnapshotUUID, device); err != nil {
		t.Fatal(err)
	}
	if err = j.EnableDirectoryCheckpoints(key, ok); err != nil {
		t.Fatal(err)
	}
	if !j.HasDirectoryCheckpoints() {
		t.Fatal("database not enabled")
	}
	return j
}

type hiddenCheckpointBlob struct {
	*repository.Repository
	hidden restic.BlobHandle
}

func (r hiddenCheckpointBlob) LookupPersistedBlobSize(h restic.BlobHandle) (uint, bool) {
	if h == r.hidden {
		return 0, false
	}
	return r.Repository.LookupPersistedBlobSize(h)
}

func TestDirectoryCheckpointRemount(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.MkdirAll("src/nested", 0700); err != nil {
		t.Fatal(err)
	}
	for i := range 96 {
		if err := os.WriteFile("src/nested/item"+strconv.Itoa(i), []byte{byte(i)}, 0600); err != nil {
			t.Fatal(err)
		}
	}
	p := filepath.Join(t.TempDir(), "job.wal")
	repo := repository.TestRepository(t)
	j := directoryJournal(t, p, repo.Key(), false, 100)
	snap, _, summary, err := New(repo, remountedFixtureFS{fs.NewLocal(), 100, 42}, Options{ResumeJournal: j}).Snapshot(t.Context(), []string{"src"}, SnapshotOptions{Time: time.Now()})
	if err != nil || summary.Files.New != 96 {
		t.Fatalf("initial backup: %v %+v", err, summary)
	}
	if err = j.FlushAndKeep(); err != nil {
		t.Fatal(err)
	}
	j = directoryJournal(t, p, repo.Key(), true, 101)
	info, err := fs.NewLocal().Lstat("src")
	if err != nil {
		t.Fatal(err)
	}
	source, err := filepath.Abs("src")
	if err != nil {
		t.Fatal(err)
	}
	d := j.boundStore(101)
	if d == nil || j.boundStore(100) != nil {
		t.Fatal("stale mount authorized")
	}
	checks, err := OpenReferenceCache(t.TempDir(), repo.Config(), repo.Key(), repo)
	if err != nil || checks == nil {
		t.Fatalf("open reference cache: %v", err)
	}
	defer checks.Close()
	s, ok := d.reusableWithCache(t.Context(), repo, "/src", source, info.Inode, checks)
	if !ok || s.Files != 96 || s.Dirs != 1 || s.Bytes != 96 || len(s.Refs) != 98 {
		t.Fatalf("invalid consolidated directory: %v %+v", ok, s)
	}
	for _, v := range []struct {
		path, source string
		inode        uint64
	}{{"/wrong", source, info.Inode}, {"/src", source + "x", info.Inode}, {"/src", source, info.Inode + 1}} {
		if _, ok := d.reusableWithCache(t.Context(), repo, v.path, v.source, v.inode, checks); ok {
			t.Fatal("accepted mismatched directory")
		}
	}
	if r := d.lookup("/src/nested", filepath.Join(source, "nested")); r != nil {
		t.Fatal("child not consolidated")
	}
	for _, ref := range s.Refs {
		if _, ok = d.reusableWithCache(t.Context(), hiddenCheckpointBlob{repo, ref.Handle}, "/src", source, info.Inode, checks); ok {
			t.Fatalf("missing reference accepted %v", ref.Handle)
		}
	}
	spy := &spyFS{FS: remountedFixtureFS{fs.NewLocal(), 101, 42}}
	run := func(r archiverRepo, skip bool) {
		t.Helper()
		spy.reset()
		next, _, sum, err := New(r, spy, Options{ResumeJournal: j, ReferenceCache: checks}).Snapshot(t.Context(), []string{"src"}, SnapshotOptions{Time: time.Now()})
		if err != nil || *next.Tree != *snap.Tree || sum.ProcessedBytes != summary.ProcessedBytes || sum.Files.New+sum.Files.Unchanged != 96 || sum.Dirs.New+sum.Dirs.Unchanged != 2 {
			t.Fatalf("resume changed tree or counters: %v %+v", err, sum)
		}
		if (spy.countPrefix("src/nested") == 0) != skip {
			t.Fatalf("skip=%v, opens=%v", skip, spy.opened)
		}
	}
	run(repo, true)
	if hits, misses := checks.Stats(); hits != 1 || misses != 1 {
		t.Fatalf("unexpected reference cache hits=%d misses=%d", hits, misses)
	}
	run(hiddenCheckpointBlob{repo, s.Refs[0].Handle}, false)
	if err = j.CloseAndRemove(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{p, d.path} {
		if _, err = os.Stat(name); !os.IsNotExist(err) {
			t.Fatalf("cleanup: %v", err)
		}
	}
}

type denyOneCheckpointFile struct{ fs.FS }

func (s denyOneCheckpointFile) OpenFile(p string, flags int, meta bool) (fs.File, error) {
	if filepath.Base(p) == "denied" {
		return nil, os.ErrPermission
	}
	return s.FS.OpenFile(p, flags, meta)
}

func TestDirectoryCheckpointNeverHidesReadError(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.MkdirAll("src/sub", 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("src/sub/denied", []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	repo := repository.TestRepository(t)
	p := filepath.Join(t.TempDir(), "job.wal")
	j := directoryJournal(t, p, repo.Key(), false, 10)
	base := remountedFixtureFS{fs.NewLocal(), 10, 42}
	a := New(repo, denyOneCheckpointFile{base}, Options{ResumeJournal: j})
	reported := false
	a.Error = func(_ string, err error) error {
		if errors.Is(err, os.ErrPermission) {
			reported = true
			return nil
		}
		return err
	}
	if _, _, _, err := a.Snapshot(t.Context(), []string{"src"}, SnapshotOptions{Time: time.Now()}); err != nil || !reported {
		t.Fatalf("failed to exercise error: %v", err)
	}
	if err := j.FlushAndKeep(); err != nil {
		t.Fatal(err)
	}
	j = directoryJournal(t, p, repo.Key(), true, 10)
	_, _, sum, err := New(repo, base, Options{ResumeJournal: j}).Snapshot(t.Context(), []string{"src"}, SnapshotOptions{Time: time.Now()})
	if err != nil || sum.Files.New != 1 {
		t.Fatalf("error hidden on resume: %v %+v", err, sum)
	}
}

func TestDirectoryCheckpointAuthentication(t *testing.T) {
	key := crypto.NewRandomKey()
	p := filepath.Join(t.TempDir(), "job.wal")
	j := directoryJournal(t, p, key, false, 10)
	n := &data.Node{Type: data.NodeTypeFile, Name: "sensitive", Inode: 123}
	if err := j.RecordCompletedFile("/sensitive", "/source/sensitive", 10, n); err != nil {
		t.Fatal(err)
	}
	if err := j.FlushAndKeep(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(j.directories.path)
	if err != nil || bytes.Contains(raw, []byte("sensitive")) {
		t.Fatal("plaintext file leaked", err)
	}
	j = directoryJournal(t, p, key, true, 11)
	if got, ok := j.LookupCompletedFile("/sensitive", "/source/sensitive", 11); !ok || got.Inode != 123 {
		t.Fatal("partial file missing")
	}
	if _, ok := j.LookupCompletedFile("/sensitive", "/wrong", 11); ok {
		t.Fatal("source mismatch")
	}
	d := j.directories
	original, err := d.db.get(d.index("/sensitive"))
	if err != nil || len(original) == 0 {
		t.Fatal("missing record", err)
	}
	if err := d.db.update(map[[32]byte][]byte{d.index("/other"): original}); err != nil {
		t.Fatal(err)
	}
	if _, ok := j.LookupCompletedFile("/other", "/source/sensitive", 11); ok {
		t.Fatal("swapped entry accepted")
	}
	original[len(original)-1] ^= 1
	if err := d.db.update(map[[32]byte][]byte{d.index("/sensitive"): original}); err != nil {
		t.Fatal(err)
	}
	if _, ok := j.LookupCompletedFile("/sensitive", "/source/sensitive", 11); ok {
		t.Fatal("damaged entry accepted")
	}
	if err := j.FlushAndKeep(); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(d.path, d.path+".saved"); err != nil {
		t.Fatal(err)
	}
	j, ok, err := OpenExistingResumeJournal(p, ResumeHeader{RepoID: "fixture", Selection: "same", VolumePath: "/src"})
	if !ok || err != nil {
		t.Fatal(err)
	}
	defer j.FlushAndKeep()
	if err = j.BindSnapshot("test", testSnapshotUUID, 12); err != nil {
		t.Fatal(err)
	}
	if err = j.EnableDirectoryCheckpoints(key, true); err == nil {
		t.Fatal("recreated missing required state")
	}
	if _, err = os.Stat(d.path); !os.IsNotExist(err) {
		t.Fatal("unexpected sidecar")
	}
	if err = os.Rename(d.path+".saved", d.path); err != nil {
		t.Fatal(err)
	}
	if err = j.EnableDirectoryCheckpoints(crypto.NewRandomKey(), true); err == nil {
		t.Fatal("wrong key accepted")
	}
	if err = j.EnableDirectoryCheckpoints(key, true); err != nil {
		t.Fatal(err)
	}
}

func TestDirectoryCheckpointLegacyFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "legacy.wal")
	h := ResumeHeader{RepoID: "legacy"}
	j, _, err := OpenResumeJournal(p, h)
	if err != nil {
		t.Fatal(err)
	}
	if err = j.SetAPFSSnapshotIdentity("test", testSnapshotUUID); err != nil {
		t.Fatal(err)
	}
	if err = j.BindSnapshot("test", testSnapshotUUID, 10); err != nil {
		t.Fatal(err)
	}
	if err = j.RecordCompletedFile("/f", "/f", 10, &data.Node{Type: data.NodeTypeFile, Name: "f"}); err != nil {
		t.Fatal(err)
	}
	if err = j.FlushAndKeep(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	j, ok, err := OpenExistingResumeJournal(p, h)
	if err != nil || !ok {
		t.Fatal(err)
	}
	defer j.FlushAndKeep()
	if err = j.BindSnapshot("test", testSnapshotUUID, 11); err != nil {
		t.Fatal(err)
	}
	if err = j.EnableDirectoryCheckpoints(crypto.NewRandomKey(), true); err != nil || j.HasDirectoryCheckpoints() {
		t.Fatal("converted legacy journal", err)
	}
	if _, ok = j.LookupCompletedFile("/f", "/f", 11); !ok {
		t.Fatal("lost legacy file")
	}
	after, err := os.ReadFile(p)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("legacy WAL changed")
	}
}

func TestDirectoryCheckpointCrash(t *testing.T) {
	// A test-only key shared by the two processes, never used for user data.
	var key crypto.Key
	key.K[0], key.R[0], key.EncryptionKey[0] = 1, 2, 3
	if p := os.Getenv("RESTIC_DIRECTORY_CRASH_TEST"); p != "" {
		j := directoryJournal(t, p, &key, false, 10)
		n := &data.Node{Type: data.NodeTypeFile, Name: "f", Inode: 42}
		if err := j.RecordCompletedFile("/f", "/f", 10, n); err != nil {
			t.Fatal(err)
		}
		if err := j.directories.flush(); err != nil {
			t.Fatal(err)
		}
		// Leave the replacement staged and exit without any cleanup.
		if err := j.RecordCompletedFile("/f", "/f", 10, &data.Node{Type: data.NodeTypeFile, Inode: 43}); err != nil {
			t.Fatal(err)
		}
		os.Exit(73)
	}
	p := filepath.Join(t.TempDir(), "crash.wal")
	cmd := exec.Command(os.Args[0], "-test.run=^TestDirectoryCheckpointCrash$")
	cmd.Env = append(os.Environ(), "RESTIC_DIRECTORY_CRASH_TEST="+p)
	raw, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 73 {
		t.Fatalf("child: %v %s", err, raw)
	}
	j := directoryJournal(t, p, &key, true, 11)
	if n, ok := j.LookupCompletedFile("/f", "/f", 11); !ok || n.Inode != 42 {
		t.Fatal("uncommitted record leaked or committed record lost")
	}
}
