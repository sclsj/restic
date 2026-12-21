//go:build darwin || linux

package archiver

import (
	"bufio"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/restic/restic/internal/data"
	"github.com/restic/restic/internal/fs"
	"github.com/restic/restic/internal/restic"
)

const auditRoot = "/System/Volumes/Data"

type auditFixtureFS struct {
	fs.FS
	root string
	deny string
}

func (s auditFixtureFS) physical(p string) string {
	return filepath.Join(s.root, strings.TrimPrefix(p, auditRoot))
}
func (s auditFixtureFS) Lstat(p string) (*fs.ExtendedFileInfo, error) {
	if p == s.deny {
		return nil, os.ErrPermission
	}
	return s.FS.Lstat(s.physical(p))
}
func (s auditFixtureFS) OpenFile(p string, flag int, meta bool) (fs.File, error) {
	return s.FS.OpenFile(s.physical(p), flag, meta)
}

func TestLegacyAudit(t *testing.T) {
	root := t.TempDir()
	source := auditFixtureFS{FS: fs.NewLocal(), root: root}
	path := filepath.Join(t.TempDir(), "history.wal")
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	name := "nested/a\\b"
	target := auditRoot + "/" + name
	check(os.Mkdir(filepath.Join(root, "nested"), 0700))
	check(os.WriteFile(filepath.Join(root, name), []byte("x"), 0600))
	check(os.WriteFile(filepath.Join(root, "skip"), nil, 0600))
	check(os.Symlink("nested", filepath.Join(root, "link")))
	h := ResumeHeader{RepoID: "repo", Selection: "policy", VolumePath: auditRoot, StartedAt: time.Now().In(time.FixedZone("offset", -5*3600))}
	j, _, err := OpenResumeJournal(path, h)
	check(err)
	check(j.SetAPFSSnapshotIdentity("pinned", "uuid"))
	check(j.SetFSEventsBoundary(999, "volume"))
	check(j.BindSnapshot("pinned", "uuid", 7))
	fi, err := source.Lstat(target)
	check(err)
	node := data.Node{Name: filepath.Base(name), Type: data.NodeTypeFile, Mode: fi.Mode, ModTime: fi.ModTime, ChangeTime: fi.ChangeTime, UID: fi.UID, GID: fi.GID, Links: fi.Links, Inode: fi.Inode, Size: 1, Content: restic.IDs{restic.Hash([]byte("x"))}}
	node.Size = 2
	check(j.RecordCompletedFile(target, target, 7, &node))
	node.Size = 1
	check(j.RecordCompletedFile(target, target, 7, &node))
	check(j.FlushAndKeep())
	check(os.Remove(path + ".lock"))
	initial, err := os.ReadFile(path)
	check(err)
	header, err := ReadLegacyHeader(path)
	check(err)
	if header.FSEventsCursor != 999 || !header.StartedAt.Equal(h.StartedAt) {
		t.Fatal("wrong original boundary")
	}
	scan := func(ctx context.Context) (LegacyAudit, error) {
		sc := NewScanner(source)
		sc.SelectByName = func(p string) bool { return filepath.Base(p) != "skip" }
		return AuditLegacyJournal(ctx, path, header, *sc, func(string, string) {})
	}
	s, err := scan(t.Context())
	check(err)
	if s != (LegacyAudit{Records: 2, Duplicates: 1, Selected: 1, Matched: 1}) {
		t.Fatal(s)
	}
	after, err := os.ReadFile(path)
	check(err)
	if !bytes.Equal(initial, after) {
		t.Fatal("WAL modified")
	}
	if _, err = os.Lstat(path + ".lock"); !os.IsNotExist(err) {
		t.Fatal("audit created a lock")
	}
	source.deny = target
	if s, err = scan(t.Context()); err == nil || s.SourceErrors != 1 || s.Unvisited != 1 {
		t.Fatal(s, err)
	}
	source.deny = ""
	check(os.WriteFile(filepath.Join(root, name), []byte("changed"), 0600))
	check(os.WriteFile(filepath.Join(root, "additional"), nil, 0600))
	if s, err = scan(t.Context()); err == nil || s.Different != 1 || s.Missing != 1 {
		t.Fatal(s, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = scan(ctx); err == nil {
		t.Fatal("cancellation ignored")
	}
	header.Selection = "wrong"
	if _, err = scan(t.Context()); err == nil || !strings.Contains(err.Error(), "identity") {
		t.Fatal(err)
	}
	header.Selection = "policy"
	check(os.WriteFile(path, initial[:len(initial)-1], 0600))
	if _, err = scan(t.Context()); err == nil || !strings.Contains(err.Error(), "incomplete") {
		t.Fatal(err)
	}
	initial[len(initial)-6] ^= 1
	check(os.WriteFile(path, initial, 0600))
	if _, err = scan(t.Context()); err == nil || !strings.Contains(err.Error(), "invalid WAL frame") {
		t.Fatal(err)
	}
	initial[9] ^= 1
	check(os.WriteFile(path, initial, 0600))
	if _, err = ReadLegacyHeader(path); err == nil {
		t.Fatal("damaged header accepted")
	}
	check(os.Symlink(path, path+".link"))
	if f, err := openLegacyFile(path + ".link"); err == nil {
		f.Close()
		t.Fatal("followed symlink")
	}
}

func TestLegacyAuditLargeFrame(t *testing.T) {
	b := bytes.Repeat([]byte{'x'}, (17<<20)+1)
	b[len(b)-1] = '\n'
	got, err := auditFrame(bufio.NewReaderSize(bytes.NewReader(b), 256<<10))
	if err != nil || !bytes.Equal(got, b) {
		t.Fatal(len(got), err)
	}
}
