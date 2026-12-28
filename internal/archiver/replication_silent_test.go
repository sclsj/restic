package archiver

import (
	"bytes"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/restic/restic/internal/apfs"
	"github.com/restic/restic/internal/data"
	"github.com/restic/restic/internal/fs"
	"github.com/restic/restic/internal/repository"
	"github.com/restic/restic/internal/restic"
)

// Model the observations at the archiver boundary. The initial view supplies
// one different byte with identical metadata. This is fault injection, not
// evidence that any particular kernel can supply these observations.
type evidenceView struct {
	fs.FS
	initial bool
	veto    bool
	reads   atomic.Int64
	checks  atomic.Int64
}

type evidenceFile struct {
	fs.File
	view *evidenceView
	pos  int
}

func (v *evidenceView) OpenFile(path string, flag int, metadataOnly bool) (fs.File, error) {
	f, err := v.FS.OpenFile(path, flag, metadataOnly)
	if err != nil || filepath.Base(path) != "item" {
		return f, err
	}
	return &evidenceFile{File: f, view: v}, nil
}

func (f *evidenceFile) ReplicationStream(ino uint64) uint64 { return ino }

func (f *evidenceFile) VetoParentReuse(uint64) bool {
	f.view.checks.Add(1)
	return f.view.veto
}

func (f *evidenceFile) Read(p []byte) (int, error) {
	n, err := f.File.Read(p)
	if f.view.initial && f.pos == 0 && n > 0 {
		p[0] = 'A'
	}
	f.pos += n
	f.view.reads.Add(int64(n))
	return n, err
}

func TestReplicationSilentEvidenceModel(t *testing.T) {
	testReplicationSilentEvidence(t, nil)
}

func testReplicationSilentEvidence(t *testing.T, signal func(uint64) *apfs.ReplicationChanges) {
	t.Chdir(t.TempDir())
	if err := os.Mkdir("src", 0700); err != nil {
		t.Fatal(err)
	}
	const item = "src/item"
	if err := os.WriteFile(item, []byte("B123"), 0600); err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(item)
	if err != nil {
		t.Fatal(err)
	}
	repo := repository.TestRepository(t)
	run := func(label string, parent *data.Snapshot, veto bool, opts Options) (*data.Snapshot, []byte) {
		t.Helper()
		view := &evidenceView{FS: fs.NewLocal(), initial: parent == nil, veto: veto}
		arch := New(repo, view, opts)
		_, id, _, err := arch.Snapshot(t.Context(), []string{"src"}, SnapshotOptions{
			ParentSnapshot: parent, Time: time.Now(),
		})
		if err != nil || id.IsNull() {
			t.Fatalf("%s publication: %v", label, err)
		}
		snap, err := data.LoadSnapshot(t.Context(), repo, id)
		if err != nil {
			t.Fatal(err)
		}
		nodes := map[string]*data.Node{}
		collectTreeFiles(t, repo, *snap.Tree, "", nodes)
		node := nodes["/"+item]
		if node == nil || node.Error != "" || node.Size != uint64(len(want)) {
			t.Fatalf("incomplete item in %s", label)
		}
		var got []byte
		for _, blob := range node.Content {
			part, err := repo.LoadBlob(t.Context(), restic.BlobHandle{Type: restic.DataBlob, ID: blob}, nil)
			if err != nil {
				t.Fatal(err)
			}
			got = append(got, part...)
		}
		t.Logf("EVIDENCE %s bytes_read=%d guard_calls=%d matches_source=%t", label, view.reads.Load(), view.checks.Load(), bytes.Equal(got, want))
		if veto && view.checks.Load() == 0 && view.reads.Load() == 0 {
			t.Fatal("guard was bypassed with no read")
		}
		return snap, got
	}
	parent, original := run("initial", nil, false, Options{ForceReadFiles: true})
	if string(original) != "A123" {
		t.Fatalf("incorrect injected bytes %q", original)
	}
	silent := Options{NativeChanged: func(uint64) bool { return false }}
	_, walk := run("walk-silent", parent, false, Options{})
	_, native := run("native-silent", parent, false, silent)
	// This model makes the old read disagree with the unchanged underlying
	// source. Suppress the independent stream evidence too. This is the
	// impossibility boundary, not a real APFS event sequence.
	owners, err := apfs.StageOwners(filepath.Join(t.TempDir(),"owners"), &apfs.ReplicationChanges{})
	if err != nil { t.Fatal(err) }
	defer owners.Abort()
	_, replica := run("replication-silent", parent, false, Options{ReplicationOwners:owners})
	if !bytes.Equal(replica,walk) || !bytes.Equal(native,walk) || !bytes.Equal(replica,original) {
		t.Fatalf("unexpected injected silence walk=%q native=%q replication=%q",walk,native,replica)
	}
	if bytes.Equal(walk, native) && !bytes.Equal(walk, want) {
		t.Log("NEGATIVE CONTROL all three methods agree on stale data under injected silence")
	}
	for _, got := range [][]byte{walk, native} {
		if !bytes.Equal(got, want) && !bytes.Equal(got, original) {
			t.Fatal("unexpected saved content")
		}
	}
	for _, tc := range []struct {
		name string
		veto bool
		opts Options
	}{
		{"walk-veto", true, Options{}},
		{"native-veto", true, silent},
		{"native-id", false, Options{NativeChanged: func(uint64) bool { return true }}},
		{"forced", false, Options{ForceReadFiles: true}},
	} {
		_, got := run(tc.name, parent, tc.veto, tc.opts)
		if !bytes.Equal(got, want) {
			t.Fatalf("%s missed the injected edit", tc.name)
		}
	}
	if signal != nil {
		st, err := fs.NewLocal().Lstat(item)
		if err != nil {
			t.Fatal(err)
		}
		for mask := 0; mask < 8; mask++ {
			nativeHit, streamHit, generationHit := mask&1 != 0, mask&2 != 0, mask&4 != 0
			changes := &apfs.ReplicationChanges{}
			if streamHit {
				changes = signal(st.Inode)
			}
			idx, err := apfs.StageOwners(filepath.Join(t.TempDir(), "owners"), changes)
			if err != nil {
				t.Fatal(err)
			}
			opts := Options{ReplicationOwners: idx, NativeChanged: func(ino uint64) bool { return nativeHit && ino == st.Inode }}
			_, got := run("combined-"+string(rune('0'+mask)), parent, generationHit, opts)
			idx.Abort()
			if idx.Files != 1 || (idx.Hits != 0) != streamHit {
				t.Fatalf("mask %d owner observation files=%d hits=%d", mask, idx.Files, idx.Hits)
			}
			if mask == 0 {
				if !bytes.Equal(got, original) {
					t.Fatal("all-silent negative control did not expose stale reuse")
				}
				continue
			}
			if !bytes.Equal(got, want) {
				t.Fatalf("mask %d missed a positive veto", mask)
			}
		}
	}
	repository.TestCheckRepo(t, repo)
}
