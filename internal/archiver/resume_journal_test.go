package archiver

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/restic/restic/internal/apfs"
	"github.com/restic/restic/internal/data"
	"github.com/restic/restic/internal/fs"
	"github.com/restic/restic/internal/repository"
	"github.com/restic/restic/internal/restic"
)

const testSnapshotUUID = "AABBCCDD-1234-4567-89AB-0123456789AB"

func TestResumeJournalCheckpointAndCRC32CRecovery(t *testing.T) {
	dir := t.TempDir()
	jPath := filepath.Join(dir, "resume.wal")

	hdr := ResumeHeader{
		RepoID:     "0123456789abcdef0123456789abcdef",
		VolumePath: "/System/Volumes/Data",
	}
	const snapName = "com.apple.TimeMachine.2026-12-09-220000.local"
	const snapDev uint64 = 42

	j, resumed, err := OpenResumeJournal(jPath, hdr)
	if err != nil {
		t.Fatalf("OpenResumeJournal create failed: %v", err)
	}
	if resumed {
		t.Fatal("expected resumed=false on fresh journal")
	}
	if err := j.SetAPFSSnapshotIdentity(snapName, testSnapshotUUID); err != nil {
		t.Fatalf("SetAPFSSnapshotName: %v", err)
	}
	if err := j.SetFSEventsBoundary(987654, "VOL-UUID-1"); err != nil {
		t.Fatalf("SetFSEventsBoundary: %v", err)
	}
	if err := j.BindSnapshot(snapName, testSnapshotUUID, snapDev); err != nil { t.Fatal(err) }

	blobID := restic.Hash([]byte("chunk-1"))
	packID := restic.Hash([]byte("pack-1"))
	node := &data.Node{
		Name:     "vm.img",
		Type:     data.NodeTypeFile,
		Size:     4096,
		DeviceID: snapDev,
		Inode:    1001,
		Content:  []restic.ID{blobID},
	}

	if err := j.RecordCompletedFile("/Users/alice/vm.img", "/Users/alice/vm.img", snapDev, node); err != nil {
		t.Fatalf("RecordCompletedFile: %v", err)
	}
	if err := j.RecordCommittedPack(packID, 32*1024*1024); err != nil {
		t.Fatalf("RecordCommittedPack: %v", err)
	}
	if err := j.RecordUploadSession(UploadSessionState{
		PackTempID: "tmp-pack-9",
		Provider:   "onedriveb",
		SessionURL: "https://graph.microsoft.com/upload/session",
		NextByte:   40 * 1024 * 1024,
		TotalBytes: 64 * 1024 * 1024,
		ExpiresAt:  time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatalf("RecordUploadSession: %v", err)
	}
	if err := j.FlushAndKeep(); err != nil {
		t.Fatalf("FlushAndKeep: %v", err)
	}

	// Append one corrupted CRC32C line and one truncated line to simulate abrupt power loss.
	f, err := os.OpenFile(jPath, os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		t.Fatalf("open WAL for corruption test: %v", err)
	}
	_, _ = f.WriteString(`{"crc32c":12345,"payload":{"kind":"file","path":"/Users/alice/corrupt.bin","source_path":"/Users/alice/corrupt.bin","node":{"name":"corrupt.bin","type":"file"}}}` + "\n")
	_, _ = f.WriteString(`{"crc32c":999,"payload":{"kind":"file","path":"/Users/alice/trun`)
	_ = f.Close()

	// Re-open journal: valid entries must be restored, corrupted/truncated entries must be rejected.
	j2, resumed2, err := OpenResumeJournal(jPath, hdr)
	if err != nil {
		t.Fatalf("OpenResumeJournal resume failed: %v", err)
	}
	if !resumed2 {
		t.Fatal("expected resumed=true on existing journal")
	}
	if j2.Header.APFSSnapshotName != snapName {
		t.Fatalf("snapshot name mismatch: got %q, want %q", j2.Header.APFSSnapshotName, snapName)
	}
	if j2.Header.FSEventsCursor != 987654 || j2.Header.FSEventsVolumeUUID != "VOL-UUID-1" {
		t.Fatalf("FSEvents boundary not persisted across WAL reopen: %+v", j2.Header)
	}

	// Before BindSnapshot, lookup MUST be rejected (cannot trust unbound WAL).
	if _, ok := j2.LookupCompletedFile("/Users/alice/vm.img", "/Users/alice/vm.img", snapDev); ok {
		t.Fatal("expected lookup to fail before BindSnapshot")
	}

	// Bind to the exact same immutable APFS snapshot & device.
	if err := j2.BindSnapshot(snapName, "OTHER-UUID", snapDev); err == nil { t.Fatal("replacement snapshot accepted") }
	if _, ok := j2.LookupCompletedFile("/Users/alice/vm.img", "/Users/alice/vm.img", snapDev); ok { t.Fatal("wrong UUID allowed reuse") }
	if err := j2.BindSnapshot(snapName, testSnapshotUUID, snapDev); err != nil { t.Fatal(err) }
	gotNode, ok := j2.LookupCompletedFile("/Users/alice/vm.img", "/Users/alice/vm.img", snapDev)
	if !ok || gotNode == nil || len(gotNode.Content) != 1 || !gotNode.Content[0].Equal(blobID) {
		t.Fatalf("expected completed file /Users/alice/vm.img with blob %v, got (%v, %+v)", blobID, ok, gotNode)
	}
	// Wrong device ID must be rejected.
	if _, ok := j2.LookupCompletedFile("/Users/alice/vm.img", "/Users/alice/vm.img", snapDev+1); ok {
		t.Fatal("expected lookup to reject file from a different device")
	}
	// Wrong canonical source path must be rejected.
	if _, ok := j2.LookupCompletedFile("/Users/alice/vm.img", "/other/alice/vm.img", snapDev); ok {
		t.Fatal("expected lookup to reject file with different canonical source path")
	}
	if _, badOK := j2.LookupCompletedFile("/Users/alice/corrupt.bin", "/Users/alice/corrupt.bin", snapDev); badOK {
		t.Fatal("corrupted CRC32C WAL entry must be rejected on replay")
	}
	if j2.Packs[packID] != 32*1024*1024 {
		t.Fatalf("expected committed pack length 32MiB, got %d", j2.Packs[packID])
	}
	if sess := j2.UploadTokens["tmp-pack-9"]; !strings.HasPrefix(sess.SessionURL, "https://") || sess.NextByte != 40*1024*1024 {
		t.Fatalf("unexpected upload session state: %+v", sess)
	}

	if err := j2.CloseAndRemove(); err != nil {
		t.Fatalf("CloseAndRemove: %v", err)
	}
	if _, err := os.Stat(jPath); !os.IsNotExist(err) {
		t.Fatalf("expected WAL file to be removed, stat err=%v", err)
	}
}

func TestResumeJournalLegacyCompatAndRepoMismatch(t *testing.T) {
	dir := t.TempDir()
	jPath := filepath.Join(dir, "legacy.wal")

	blobID := restic.Hash([]byte("legacy-blob"))
	const snapName = "com.apple.TimeMachine.2026-12-09-100000.local"
	const snapDev uint64 = 77
	// Simulate a legacy unframed WAL with source_path and APFS snapshot binding.
	legacyContent := `{"kind":"header","header":{"repo_id":"repo-aaa","apfs_snapshot_name":"` + snapName + `","volume_path":"/System/Volumes/Data"}}` + "\n" +
		`{"kind":"file","path":"/Users/alice/old.dat","source_path":"/Users/alice/old.dat","node":{"name":"old.dat","type":"file","size":123,"device_id":77,"content":["` + blobID.String() + `"]}}` + "\n"
	if err := os.WriteFile(jPath, []byte(legacyContent), 0600); err != nil {
		t.Fatalf("write legacy WAL: %v", err)
	}

	// Name-only legacy checkpoints are deliberately no longer trusted.
	j, resumed, err := OpenResumeJournal(jPath, ResumeHeader{RepoID: "repo-aaa"})
	if err != nil {
		t.Fatalf("OpenResumeJournal legacy: %v", err)
	}
	if resumed { t.Fatal("name-only legacy journal was trusted") }
	if err := j.BindSnapshot(snapName, testSnapshotUUID, snapDev); err == nil { t.Fatal("legacy source unexpectedly bound") }
	if _, ok := j.LookupCompletedFile("/Users/alice/old.dat", "/Users/alice/old.dat", snapDev); ok { t.Fatal("legacy file unexpectedly reused") }
	_ = j.FlushAndKeep()

	// Legacy entry WITHOUT source_path must NOT be trusted for reuse.
	noSrcPath := filepath.Join(dir, "nosrc.wal")
	noSrcContent := `{"kind":"header","header":{"repo_id":"repo-aaa","apfs_snapshot_name":"` + snapName + `","volume_path":"/System/Volumes/Data"}}` + "\n" +
		`{"kind":"file","path":"/Users/alice/old.dat","node":{"name":"old.dat","type":"file","size":123,"device_id":77,"content":["` + blobID.String() + `"]}}` + "\n"
	if err := os.WriteFile(noSrcPath, []byte(noSrcContent), 0600); err != nil {
		t.Fatalf("write nosrc WAL: %v", err)
	}
	jNoSrc, _, err := OpenResumeJournal(noSrcPath, ResumeHeader{RepoID: "repo-aaa"})
	if err != nil {
		t.Fatalf("OpenResumeJournal nosrc: %v", err)
	}
	jNoSrc.BindSnapshot(snapName, testSnapshotUUID, snapDev)
	if _, ok := jNoSrc.LookupCompletedFile("/Users/alice/old.dat", "/Users/alice/old.dat", snapDev); ok {
		t.Fatal("entry missing source_path must be rejected")
	}
	_ = jNoSrc.CloseAndRemove()

	// Different RepoID must NOT reuse entries from another repository.
	jOther, resumedOther, err := OpenResumeJournal(jPath, ResumeHeader{RepoID: "repo-bbb"})
	if err != nil {
		t.Fatalf("OpenResumeJournal different repo: %v", err)
	}
	if resumedOther {
		t.Fatal("expected resumed=false when RepoID differs")
	}
	jOther.BindSnapshot(snapName, testSnapshotUUID, snapDev)
	if _, ok := jOther.LookupCompletedFile("/Users/alice/old.dat", "/Users/alice/old.dat", snapDev); ok {
		t.Fatal("mismatched RepoID must not leak completed files from previous journal")
	}
	_ = jOther.CloseAndRemove()
}

func TestResumeJournalRemoteIndexVerificationLogic(t *testing.T) {
	dir := t.TempDir()
	jPath := filepath.Join(dir, "verify.wal")

	b1 := restic.Hash([]byte("committed-blob-1"))
	b2 := restic.Hash([]byte("unflushed-blob-2"))
	const snapName = "com.apple.TimeMachine.2026-12-10-010000.local"
	const snapDev uint64 = 99

	j, _, err := OpenResumeJournal(jPath, ResumeHeader{RepoID: "repo-verify"})
	if err != nil {
		t.Fatalf("OpenResumeJournal: %v", err)
	}
	defer func() { _ = j.CloseAndRemove() }()
	if err := j.SetAPFSSnapshotIdentity(snapName, testSnapshotUUID); err != nil {
		t.Fatalf("SetAPFSSnapshotName: %v", err)
	}
	if err := j.BindSnapshot(snapName, testSnapshotUUID, snapDev); err != nil { t.Fatal(err) }

	if err := j.RecordCompletedFile("/a.bin", "/src/a.bin", snapDev, &data.Node{
		Name: "a.bin", Type: data.NodeTypeFile, Size: 100, DeviceID: snapDev, Content: []restic.ID{b1},
	}); err != nil {
		t.Fatalf("RecordCompletedFile a.bin: %v", err)
	}
	if err := j.RecordCompletedFile("/b.bin", "/src/b.bin", snapDev, &data.Node{
		Name: "b.bin", Type: data.NodeTypeFile, Size: 200, DeviceID: snapDev, Content: []restic.ID{b1, b2},
	}); err != nil {
		t.Fatalf("RecordCompletedFile b.bin: %v", err)
	}

	remoteIndex := map[restic.ID]bool{b1: true}
	verifyNode := func(snPath, srcPath string) bool {
		prev, ok := j.LookupCompletedFile(snPath, srcPath, snapDev)
		if !ok {
			return false
		}
		for _, id := range prev.Content {
			if !remoteIndex[id] {
				return false
			}
		}
		return true
	}

	if !verifyNode("/a.bin", "/src/a.bin") {
		t.Fatal("expected /a.bin to be safely resumable when all blobs exist in remote index")
	}
	if verifyNode("/b.bin", "/src/b.bin") {
		t.Fatal("expected /b.bin to force re-upload when b2 was unflushed before crash")
	}
}

// Reproduces P1 bug: "Resume can silently discard edits made after interruption"
// Interrupting after journaling an empty file on a live filesystem, writing new contents,
// and resuming MUST archive the new contents rather than reusing the stale empty node.
func TestResumeJournalDoesNotDiscardEditsOnLiveFSOrWrongSnapshot(t *testing.T) {
	ctx := context.Background()
	repo, _, _ := repository.TestRepositoryWithVersion(t, 2)
	srcDir := t.TempDir()
	jPath := filepath.Join(t.TempDir(), "live.wal")

	filePath := filepath.Join(srcDir, "edited.txt")
	if err := os.WriteFile(filePath, nil, 0644); err != nil {
		t.Fatalf("create empty file: %v", err)
	}

	// Simulate an interrupted live-FS backup that opened a WAL without an APFS snapshot.
	j1, resumed, err := OpenResumeJournal(jPath, ResumeHeader{RepoID: repo.Config().ID.String()})
	if err != nil || resumed {
		t.Fatalf("OpenResumeJournal #1: resumed=%v err=%v", resumed, err)
	}
	arch1 := New(repo, fs.NewLocal(), Options{ResumeJournal: j1})
	if _, _, _, err := arch1.Snapshot(ctx, []string{srcDir}, SnapshotOptions{}); err != nil {
		t.Fatalf("arch1.Snapshot: %v", err)
	}
	_ = j1.FlushAndKeep()

	// Edit the previously-empty file after interruption!
	wantContent := []byte("new-contents-written-after-interruption\n")
	if err := os.WriteFile(filePath, wantContent, 0644); err != nil {
		t.Fatalf("edit file: %v", err)
	}

	// Re-open WAL on live FS: must NOT mark resumed and must archive the new contents.
	j2, resumed2, err := OpenResumeJournal(jPath, ResumeHeader{RepoID: repo.Config().ID.String()})
	if err != nil {
		t.Fatalf("OpenResumeJournal #2: %v", err)
	}
	if resumed2 {
		t.Fatal("live-FS WAL without immutable APFS snapshot must not resume")
	}
	defer func() { _ = j2.CloseAndRemove() }()

	arch2 := New(repo, fs.NewLocal(), Options{ResumeJournal: j2})
	snap2, _, _, err := arch2.Snapshot(ctx, []string{srcDir}, SnapshotOptions{})
	if err != nil {
		t.Fatalf("arch2.Snapshot: %v", err)
	}

	got := readArchivedFileBytes(t, ctx, repo, *snap2.Tree, filePath)
	if !bytes.Equal(got, wantContent) {
		t.Fatalf("resumed live-FS backup discarded post-interruption edit: got %q, want %q", got, wantContent)
	}

	// Also verify: even if a WAL claims an APFS snapshot name and has a stale empty-file entry,
	// if the file is modified and either snapshot name differs or file size/device differs,
	// Archiver MUST NOT reuse the stale empty node!
	var st syscall.Stat_t
	if err := syscall.Stat(filePath, &st); err != nil {
		t.Fatalf("stat: %v", err)
	}
	jFakePath := filepath.Join(t.TempDir(), "fake.wal")
	jFake, _, err := OpenResumeJournal(jFakePath, ResumeHeader{RepoID: repo.Config().ID.String()})
	if err != nil {
		t.Fatalf("OpenResumeJournal fake: %v", err)
	}
	const snapA = "com.apple.TimeMachine.2026-12-10-050000.local"
	_ = jFake.SetAPFSSnapshotIdentity(snapA, testSnapshotUUID)
	if err := jFake.BindSnapshot(snapA, testSnapshotUUID, uint64(st.Dev)); err != nil { t.Fatal(err) }
	// Record stale empty node with size 0 while actual file now has len(wantContent).
	_ = jFake.RecordCompletedFile(filepath.ToSlash(filePath), filePath, uint64(st.Dev), &data.Node{
		Name: "edited.txt", Type: data.NodeTypeFile, Size: 0, DeviceID: uint64(st.Dev), Inode: st.Ino, Content: []restic.ID{},
	})

	arch3 := New(repo, fs.NewLocal(), Options{ResumeJournal: jFake})
	snap3, _, _, err := arch3.Snapshot(ctx, []string{srcDir}, SnapshotOptions{})
	if err != nil {
		t.Fatalf("arch3.Snapshot: %v", err)
	}
	got3 := readArchivedFileBytes(t, ctx, repo, *snap3.Tree, filePath)
	if !bytes.Equal(got3, wantContent) {
		t.Fatalf("stale journal entry with size mismatch was reused: got %q, want %q", got3, wantContent)
	}
	_ = jFake.CloseAndRemove()
}

// Reproduces P1 bugs:
// - "Dump silently returns truncated sparse files"
// - "Clone deduplication trusts reusable physical addresses on a live volume"
func TestSparseFileFullLogicalStreamAndSnapshotBoundCloneCache(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("APFS sparse/clone extent test requires macOS")
	}
	ctx := context.Background()
	repo, _, _ := repository.TestRepositoryWithVersion(t, 2)
	srcDir := t.TempDir()

	// Create a 32 MiB sparse file with distinct data at start and tail.
	const totalSize = 32 * 1024 * 1024
	head := bytes.Repeat([]byte("HEAD"), 4096) // 16 KiB
	tail := bytes.Repeat([]byte("TAIL"), 4096) // 16 KiB
	sparsePath := filepath.Join(srcDir, "sparse-32m.img")
	f, err := os.Create(sparsePath)
	if err != nil {
		t.Fatalf("create sparse file: %v", err)
	}
	if _, err := f.WriteAt(head, 0); err != nil {
		_ = f.Close()
		t.Fatalf("write head: %v", err)
	}
	if _, err := f.WriteAt(tail, int64(totalSize-len(tail))); err != nil {
		_ = f.Close()
		t.Fatalf("write tail: %v", err)
	}
	if err := f.Truncate(totalSize); err != nil {
		_ = f.Close()
		t.Fatalf("truncate: %v", err)
	}
	_ = f.Close()

	// Clone cache with SnapshotDevice=0 (unbound/live volume) MUST NOT reuse cached physical offsets!
	unboundCache := apfs.NewCloneExtentCache()
	var st syscall.Stat_t
	if err := syscall.Stat(sparsePath, &st); err != nil {
		t.Fatalf("stat: %v", err)
	}
	// Poison the unbound cache at every possible offset on st.Dev with a bogus blob ID.
	em, err := queryExtentsFromPath(sparsePath)
	if err != nil {
		t.Fatalf("queryExtents: %v", err)
	}
	for _, ext := range em.Extents {
		if !ext.IsHole && ext.PhysicalOffset > 0 {
			unboundCache.RecordVerified(em.DeviceID, ext.PhysicalOffset, ext.Length, []restic.ID{restic.Hash([]byte("poison"))},restic.Hash([]byte("poison")))
		}
	}

	arch := New(repo, fs.NewLocal(), Options{
		APFSSparse:     true,
		APFSCloneCache: unboundCache, // SnapshotDevice == 0 => must be ignored!
	})
	snap, _, _, err := arch.Snapshot(ctx, []string{srcDir}, SnapshotOptions{})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	// Reconstruct logical byte stream by concatenating node.Content blobs (exact same path as `restic dump`).
	node := findArchivedNode(t, ctx, repo, *snap.Tree, sparsePath)
	if _, ok := node.GenericAttributes[data.TypeDarwinSparse]; !ok {
		t.Fatalf("expected darwin.sparse attribute on archived sparse node, got %v", node.GenericAttributes)
	}
	got := readNodeBlobs(t, ctx, repo, node)
	if len(got) != totalSize {
		t.Fatalf("dump/concatenated sparse file truncated: got %d bytes, want %d bytes", len(got), totalSize)
	}
	if !bytes.Equal(got[:len(head)], head) {
		t.Fatal("sparse file head bytes mismatch")
	}
	if !bytes.Equal(got[totalSize-len(tail):], tail) {
		t.Fatalf("sparse file tail bytes mismatch at offset %d", totalSize-len(tail))
	}
	// Check middle hole is all zero.
	for i := len(head); i < totalSize-len(tail); i += 4096 {
		if got[i] != 0 {
			t.Fatalf("expected zero inside sparse hole at offset %d, got 0x%02x", i, got[i])
		}
	}
	if unboundCache.Hits != 0 {
		t.Fatalf("unbound CloneExtentCache (SnapshotDevice=0) must never serve cache hits, got %d", unboundCache.Hits)
	}
}

func queryExtentsFromPath(p string) (*apfs.ExtentMap, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return apfs.QueryExtents(f)
}

func findArchivedNode(t *testing.T, ctx context.Context, repo restic.Repository, rootTreeID restic.ID, absPath string) *data.Node {
	t.Helper()
	parts := strings.Split(strings.TrimPrefix(filepath.ToSlash(absPath), "/"), "/")
	curTreeID := rootTreeID
	for i, part := range parts {
		tree, err := data.LoadTree(ctx, repo, curTreeID)
		if err != nil {
			t.Fatalf("LoadTree(%v): %v", curTreeID, err)
		}
		var found *data.Node
		for item := range tree {
			if item.Error != nil {
				t.Fatalf("tree item error: %v", item.Error)
			}
			if item.Node.Name == part {
				found = item.Node
				break
			}
		}
		if found == nil {
			t.Fatalf("path component %q not found in tree while looking up %q", part, absPath)
		}
		if i == len(parts)-1 {
			return found
		}
		if found.Subtree == nil {
			t.Fatalf("component %q is not a dir", part)
		}
		curTreeID = *found.Subtree
	}
	t.Fatalf("empty path")
	return nil
}

func readNodeBlobs(t *testing.T, ctx context.Context, repo restic.Repository, node *data.Node) []byte {
	t.Helper()
	var out bytes.Buffer
	for _, id := range node.Content {
		buf, err := repo.LoadBlob(ctx, restic.BlobHandle{Type: restic.DataBlob, ID: id}, nil)
		if err != nil {
			t.Fatalf("LoadBlob(%v): %v", id, err)
		}
		out.Write(buf)
	}
	return out.Bytes()
}

func readArchivedFileBytes(t *testing.T, ctx context.Context, repo restic.Repository, rootTreeID restic.ID, absPath string) []byte {
	t.Helper()
	return readNodeBlobs(t, ctx, repo, findArchivedNode(t, ctx, repo, rootTreeID, absPath))
}



func TestResumeJournalExclusiveOwnership(t *testing.T) {
	path := filepath.Join(t.TempDir(), "resume.wal")
	hdr := ResumeHeader{RepoID:"repo", Selection:"selection"}
	first, _, err := OpenResumeJournal(path, hdr)
	if err != nil { t.Fatal(err) }
	defer first.FlushAndKeep()
	if err := first.SetAPFSSnapshotIdentity("snapshot", testSnapshotUUID); err != nil { t.Fatal(err) }
	if second, _, err := OpenResumeJournal(path, hdr); err == nil {
		_ = second.FlushAndKeep()
		t.Fatal("concurrent writer acquired the same journal")
	}
	if err := first.FlushAndKeep(); err != nil { t.Fatal(err) }
	second, resumed, err := OpenResumeJournal(path, hdr)
	if err != nil || !resumed { t.Fatalf("released lock did not permit resume: %v %v", resumed, err) }
	defer second.FlushAndKeep()
	// A stale handle must not delete the WAL now owned by another backup.
	if err := first.CloseAndRemove(); err != nil { t.Fatal(err) }
	if _, err := os.Stat(path); err != nil { t.Fatal(err) }
	if err := second.CloseAndRemove(); err != nil { t.Fatal(err) }
}

func TestResumeJournalSelectionMismatch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "resume.wal")
	j, _, err := OpenResumeJournal(path, ResumeHeader{RepoID:"repo", Selection:"A"})
	if err != nil { t.Fatal(err) }
	if err := j.SetAPFSSnapshotIdentity("snapshot-A", testSnapshotUUID); err != nil { t.Fatal(err) }
	if err := j.FlushAndKeep(); err != nil { t.Fatal(err) }
	j, resumed, err := OpenResumeJournal(path, ResumeHeader{RepoID:"repo", Selection:"B"})
	if err != nil { t.Fatal(err) }
	defer j.CloseAndRemove()
	if resumed || j.Header.APFSSnapshotName != "" || j.Header.Selection != "B" {
		t.Fatalf("different backup selection reused an old source: %+v", j.Header)
	}
}

func TestResumeJournalSeparatesArchiveAndMountDevices(t *testing.T){
	p:=filepath.Join(t.TempDir(),"resume.wal")
	h:=ResumeHeader{RepoID:"repo",Selection:"selection"}
	j,_,err:=OpenResumeJournal(p,h)
	if err!=nil{t.Fatal(err)}
	if err:=j.SetAPFSSnapshotIdentity("snapshot",testSnapshotUUID);err!=nil{t.Fatal(err)}
	if err:=j.BindSnapshot("snapshot",testSnapshotUUID,100);err!=nil{t.Fatal(err)}
	// The archived device is the source volume, not the mounted snapshot.
	n:=&data.Node{Name:"file",Type:data.NodeTypeFile,DeviceID:42,Inode:7,Size:4,Content:[]restic.ID{restic.Hash([]byte("data"))}}
	if err:=j.RecordCompletedFile("/wrong","/src/wrong",42,n);err!=nil{t.Fatal(err)}
	if _,ok:=j.LookupCompletedFile("/wrong","/src/wrong",100);ok{t.Fatal("archive device authorized a checkpoint")}
	if err:=j.RecordCompletedFile("/file","/src/file",100,n);err!=nil{t.Fatal(err)}
	if err:=j.FlushAndKeep();err!=nil{t.Fatal(err)}
	j,ok,err:=OpenResumeJournal(p,h)
	if err!=nil||!ok{t.Fatalf("reopen: %v %v",ok,err)}
	defer j.CloseAndRemove()
	if err:=j.BindSnapshot("snapshot",testSnapshotUUID,101);err!=nil{t.Fatal(err)}
	if _,ok:=j.LookupCompletedFile("/file","/src/file",100);ok{t.Fatal("old mount accepted")}
	if got,ok:=j.LookupCompletedFile("/file","/src/file",101);!ok||got.DeviceID!=42{t.Fatal("stable archive identity lost on remount")}
}
