package archiver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/restic/restic/internal/data"
	"github.com/restic/restic/internal/restic"
)

func TestResumeJournalCheckpointAndCRC32CRecovery(t *testing.T) {
	dir := t.TempDir()
	jPath := filepath.Join(dir, "resume.wal")

	hdr := ResumeHeader{
		RepoID:     "0123456789abcdef0123456789abcdef",
		VolumePath: "/System/Volumes/Data",
	}
	const snapName = "com.apple.TimeMachine.2026-12-09-220000.local"

	j, resumed, err := OpenResumeJournal(jPath, hdr)
	if err != nil {
		t.Fatalf("OpenResumeJournal create failed: %v", err)
	}
	if resumed {
		t.Fatal("expected resumed=false on fresh journal")
	}
	if err := j.SetAPFSSnapshotName(snapName); err != nil {
		t.Fatalf("SetAPFSSnapshotName: %v", err)
	}

	blobID := restic.Hash([]byte("chunk-1"))
	packID := restic.Hash([]byte("pack-1"))
	node := &data.Node{
		Name:    "vm.img",
		Type:    data.NodeTypeFile,
		Size:    4096,
		Content: []restic.ID{blobID},
	}

	if err := j.RecordCompletedFile("/Users/alice/vm.img", node); err != nil {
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
	_, _ = f.WriteString(`{"crc32c":12345,"payload":{"kind":"file","path":"/Users/alice/corrupt.bin","node":{"name":"corrupt.bin","type":"file"}}}` + "\n")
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
	gotNode, ok := j2.LookupCompletedFile("/Users/alice/vm.img")
	if !ok || gotNode == nil || len(gotNode.Content) != 1 || !gotNode.Content[0].Equal(blobID) {
		t.Fatalf("expected completed file /Users/alice/vm.img with blob %v, got (%v, %+v)", blobID, ok, gotNode)
	}
	if _, badOK := j2.LookupCompletedFile("/Users/alice/corrupt.bin"); badOK {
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
	// Simulate a legacy unframed WAL (header + file entry without CRC32C envelope).
	legacyContent := `{"kind":"header","header":{"repo_id":"repo-aaa","apfs_snapshot_name":"com.apple.TimeMachine.2026-12-09-100000.local","volume_path":"/System/Volumes/Data"}}` + "\n" +
		`{"kind":"file","path":"/Users/alice/old.dat","node":{"name":"old.dat","type":"file","size":123,"content":["` + blobID.String() + `"]}}` + "\n"
	if err := os.WriteFile(jPath, []byte(legacyContent), 0600); err != nil {
		t.Fatalf("write legacy WAL: %v", err)
	}

	// Same repo ID replays cleanly.
	j, resumed, err := OpenResumeJournal(jPath, ResumeHeader{RepoID: "repo-aaa"})
	if err != nil {
		t.Fatalf("OpenResumeJournal legacy: %v", err)
	}
	if !resumed {
		t.Fatal("expected resumed=true for matching legacy WAL")
	}
	if n, ok := j.LookupCompletedFile("/Users/alice/old.dat"); !ok || n == nil || len(n.Content) != 1 || !n.Content[0].Equal(blobID) {
		t.Fatalf("expected legacy file entry to replay, got (%v, %+v)", ok, n)
	}
	_ = j.FlushAndKeep()

	// Different RepoID must NOT reuse entries from another repository.
	jOther, resumedOther, err := OpenResumeJournal(jPath, ResumeHeader{RepoID: "repo-bbb"})
	if err != nil {
		t.Fatalf("OpenResumeJournal different repo: %v", err)
	}
	if resumedOther {
		t.Fatal("expected resumed=false when RepoID differs")
	}
	if _, ok := jOther.LookupCompletedFile("/Users/alice/old.dat"); ok {
		t.Fatal("mismatched RepoID must not leak completed files from previous journal")
	}
	_ = jOther.CloseAndRemove()
}

func TestResumeJournalRemoteIndexVerificationLogic(t *testing.T) {
	dir := t.TempDir()
	jPath := filepath.Join(dir, "verify.wal")

	b1 := restic.Hash([]byte("committed-blob-1"))
	b2 := restic.Hash([]byte("unflushed-blob-2"))

	j, _, err := OpenResumeJournal(jPath, ResumeHeader{RepoID: "repo-verify"})
	if err != nil {
		t.Fatalf("OpenResumeJournal: %v", err)
	}
	defer func() { _ = j.CloseAndRemove() }()

	if err := j.RecordCompletedFile("/a.bin", &data.Node{
		Name: "a.bin", Type: data.NodeTypeFile, Size: 100, Content: []restic.ID{b1},
	}); err != nil {
		t.Fatalf("RecordCompletedFile a.bin: %v", err)
	}
	if err := j.RecordCompletedFile("/b.bin", &data.Node{
		Name: "b.bin", Type: data.NodeTypeFile, Size: 200, Content: []restic.ID{b1, b2},
	}); err != nil {
		t.Fatalf("RecordCompletedFile b.bin: %v", err)
	}

	remoteIndex := map[restic.ID]bool{b1: true}
	verifyNode := func(snPath string) bool {
		prev, ok := j.LookupCompletedFile(snPath)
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

	if !verifyNode("/a.bin") {
		t.Fatal("expected /a.bin to be safely resumable when all blobs exist in remote index")
	}
	if verifyNode("/b.bin") {
		t.Fatal("expected /b.bin to force re-upload when b2 was unflushed before crash")
	}
}

