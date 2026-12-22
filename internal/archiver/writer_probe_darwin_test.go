//go:build darwin && cgo && writerprobe

package archiver

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/restic/restic/internal/apfs"
	"github.com/restic/restic/internal/data"
	"github.com/restic/restic/internal/fs"
	"github.com/restic/restic/internal/fsevents"
	"github.com/restic/restic/internal/repository"
	"golang.org/x/sys/unix"
)

// The prototype can only add invalidations. A denied or raced descriptor
// table cannot justify discarding any of the normal consistency checks.
func writerPlan(entries []fsevents.DirtyEntry, complete bool) Options {
	if !complete {
		return Options{ForceReadFiles: true}
	}
	return Options{FSEventsDirtyIndex: fsevents.NewDirtyPathIndex(entries)}
}

func TestWriterBoundary(t *testing.T) {
	if os.Getenv("RESTIC_WRITER_CI") != "1" || os.Getenv("GITHUB_ACTIONS") != "true" || os.Geteuid() != 0 {
		t.Skip("disposable Mac only")
	}
	root, err := os.MkdirTemp("/private/tmp", "writer-test-")
	workloadOK(t, err)
	defer os.RemoveAll(root)
	t.Chdir(root)
	for _, dir := range []string{"src/a", "src/b", "src/c", "src/d", "src/e", "src/clean"} {
		workloadOK(t, os.MkdirAll(dir, 0700))
	}
	names := []string{"src/a/append", "src/b/alias", "src/c/same", "src/d/mapped", "src/e/transient", "src/clean/sentinel"}
	for i, n := range names {
		if i == 1 {
			workloadOK(t, os.Link(names[0], n))
		} else {
			workloadOK(t, os.WriteFile(n, make([]byte, 4096), 0600))
		}
	}
	open := func(i int) *os.File { f, e := os.OpenFile(names[i], os.O_RDWR, 0); workloadOK(t, e); return f }
	logFile, same, mapped := open(0), open(2), open(3)
	defer logFile.Close()
	defer same.Close()
	mem, err := unix.Mmap(int(mapped.Fd()), 0, 4096, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_SHARED)
	workloadOK(t, err)
	defer unix.Munmap(mem)
	workloadOK(t, mapped.Close())
	info, err := os.Stat("src")
	workloadOK(t, err)
	dev := uint32(info.Sys().(*syscall.Stat_t).Dev)
	repo := repository.TestRepository(t)
	snapshot := func(source fs.FS, parent *data.Snapshot, opt Options) *data.Snapshot {
		_, id, _, err := New(repo, source, opt).Snapshot(t.Context(), []string{"src"}, SnapshotOptions{ParentSnapshot: parent, Time: time.Now()})
		workloadOK(t, err)
		s, err := data.LoadSnapshot(t.Context(), repo, id)
		workloadOK(t, err)
		return s
	}
	freeze := func() *apfs.SnapshotHandle {
		h, e := apfs.CreateOrResumeSnapshot(t.Context(), apfs.SnapshotConfig{VolumePath: apfs.DefaultDataVolume})
		workloadOK(t, e)
		t.Cleanup(func() { workloadOK(t, h.Cleanup()) })
		return h
	}
	first := freeze()
	parent := snapshot(apfs.NewSnapshotFS(fs.NewLocal(), first), nil, Options{ForceReadFiles: true})
	_, err = logFile.WriteAt([]byte("append"), 4096)
	workloadOK(t, err)
	_, err = same.WriteAt([]byte("same"), 8)
	workloadOK(t, err)
	workloadOK(t, logFile.Sync())
	workloadOK(t, same.Sync())
	mem[0] = 42
	workloadOK(t, unix.Msync(mem, unix.MS_SYNC))
	start := time.Now()
	for range 100 {
		_, ok := sampleWriterInodes(dev)
		if !ok {
			t.Fatal("incomplete writer sample")
		}
	}
	elapsed := time.Since(start)
	before, ok := sampleWriterInodes(dev)
	if !ok {
		t.Fatal("pre-snapshot enumeration failed")
	}
	transient := open(4)
	_, err = transient.WriteAt([]byte("gap"), 1)
	workloadOK(t, err)
	workloadOK(t, transient.Close())
	time.Sleep(2 * time.Second)
	second := freeze()
	after, ok := sampleWriterInodes(dev)
	if !ok {
		t.Fatal("post-snapshot enumeration failed")
	}
	if first.UUID == second.UUID {
		t.Fatal("expected distinct endpoints")
	}
	// Prove that all plans consume the frozen endpoint, even with a later write.
	_, err = same.WriteAt([]byte("live"), 8)
	workloadOK(t, err)
	view := apfs.NewSnapshotFS(fs.NewLocal(), second)
	abs, err := filepath.Abs("src")
	workloadOK(t, err)
	events := []fsevents.DirtyEntry{{Path: filepath.Join(abs, "clean", "sentinel")}}
	silent := snapshot(view, parent, writerPlan(events, true))
	force := snapshot(view, parent, Options{ForceReadFiles: true})
	if *silent.Tree == *force.Tree {
		t.Fatal("silent negative control did not expose the missing writes")
	}
	matched := map[string]bool{}
	startResolve := time.Now()
	// A bounded synthetic namespace provides the alias oracle. This is a full
	// frozen enumeration, not a proposed production path index.
	frozen := second.ResolveSnapshotPath(abs)
	workloadOK(t, filepath.Walk(frozen, func(p string, fi os.FileInfo, e error) error {
		if e != nil {
			return e
		}
		if !fi.Mode().IsRegular() {
			return nil
		}
		st := fi.Sys().(*syscall.Stat_t)
		if uint64(st.Dev) != second.DeviceID() {
			t.Fatal("wrong snapshot device")
		}
		if before[st.Ino] || after[st.Ino] {
			rel, e := filepath.Rel(frozen, p)
			if e != nil {
				return e
			}
			matched[rel] = true
			events = append(events, fsevents.DirtyEntry{Path: filepath.Join(abs, rel)})
		}
		return nil
	}))
	resolveTime := time.Since(startResolve)
	if !matched["a/append"] || !matched["b/alias"] || !matched["c/same"] || matched["d/mapped"] || matched["e/transient"] {
		t.Fatalf("unexpected synthetic matches %v", matched)
	}
	opt := writerPlan(events, true)
	for _, p := range []string{"a", "b", "c", "a/append", "b/alias", "c/same"} {
		if opt.FSEventsDirtyIndex.ShouldSkipDir(filepath.Join(abs, p)) {
			t.Fatal("missed writer or ancestor")
		}
	}
	partial := snapshot(view, parent, opt)
	for _, p := range []string{"/src/a/append", "/src/b/alias", "/src/c/same"} {
		if string(readArchivedFileBytes(t, t.Context(), repo, *partial.Tree, p)) != string(readArchivedFileBytes(t, t.Context(), repo, *force.Tree, p)) {
			t.Fatalf("stale writer %s", p)
		}
	}
	for _, p := range []string{"/src/d/mapped", "/src/e/transient"} {
		if string(readArchivedFileBytes(t, t.Context(), repo, *partial.Tree, p)) == string(readArchivedFileBytes(t, t.Context(), repo, *force.Tree, p)) {
			t.Fatalf("expected uncovered negative control %s", p)
		}
	}
	denied := writerPlan(events, false)
	if denied.FSEventsDirtyIndex != nil || !denied.ForceReadFiles {
		t.Fatal("permission gap trusted")
	}
	assertLogicalSnapshotEqual(t, repo, snapshot(view, parent, denied), force)
	walk := snapshot(view, parent, Options{})
	t.Logf("WRITER aliases=%d sample_100=%v frozen_walk=%v mapped_after_close=miss transient=miss parent_walk_matches=%t permission_gap=forced", len(matched), elapsed, resolveTime, *walk.Tree == *force.Tree)
	repository.TestCheckRepo(t, repo)
}
