package archiver

import (
	"bufio"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/restic/restic/internal/data"
	"github.com/restic/restic/internal/restic"
)

var journalCRC32CTable = crc32.MakeTable(crc32.Castagnoli)

// ResumeJournal persists completed file nodes, committed packs, and in-flight
// cloud provider upload sessions (Box chunked session IDs / OneDrive Graph uploadUrls)
// bound to a pinned APFS snapshot name so an interrupted initial or incremental backup
// resumes from the exact checkpoint instead of restarting from byte 0.
type ResumeJournal struct {
	mu           sync.Mutex
	path         string
	file         *os.File
	Header       ResumeHeader
	Files        map[string]*data.Node
	Packs        map[restic.ID]int64
	UploadTokens map[string]UploadSessionState
}

type ResumeHeader struct {
	Version          int       `json:"version"`
	RepoID           string    `json:"repo_id"`
	APFSSnapshotName string    `json:"apfs_snapshot_name"`
	VolumePath       string    `json:"volume_path"`
	FSEventsCursor   uint64    `json:"fsevents_cursor,omitempty"`
	StartedAt        time.Time `json:"started_at"`
}

// UploadSessionState stores resumable provider upload metadata for large 32–64 MiB packs.
type UploadSessionState struct {
	PackTempID    string    `json:"pack_temp_id"`
	Provider      string    `json:"provider"` // "box" or "onedriveb"
	SessionURL    string    `json:"session_url,omitempty"`
	SessionID     string    `json:"session_id,omitempty"`
	NextByte      int64     `json:"next_byte"`
	TotalBytes    int64     `json:"total_bytes"`
	UploadedParts []int     `json:"uploaded_parts,omitempty"`
	ExpiresAt     time.Time `json:"expires_at"`
}

type journalEntry struct {
	Kind    string              `json:"kind"` // "header", "file", "pack", "upload_session"
	Header  *ResumeHeader       `json:"header,omitempty"`
	Path    string              `json:"path,omitempty"`
	Node    *data.Node          `json:"node,omitempty"`
	PackID  *restic.ID          `json:"pack_id,omitempty"`
	PackLen int64               `json:"pack_len,omitempty"`
	Session *UploadSessionState `json:"session,omitempty"`
}

// journalFrame wraps a JSON-encoded journalEntry with a Castagnoli CRC32C checksum
// so bit-flips or partial writes from abrupt power loss are deterministically rejected.
type journalFrame struct {
	CRC32C  uint32          `json:"crc32c"`
	Payload json.RawMessage `json:"payload"`
}

// OpenResumeJournal loads an existing WAL checkpoint journal or initializes a new one.
func OpenResumeJournal(path string, expectedHeader ResumeHeader) (*ResumeJournal, bool, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, false, err
	}

	j := &ResumeJournal{
		path:         path,
		Header:       expectedHeader,
		Files:        make(map[string]*data.Node, 4096),
		Packs:        make(map[restic.ID]int64, 512),
		UploadTokens: make(map[string]UploadSessionState, 16),
	}

	resumed := false
	if existing, err := os.Open(path); err == nil {
		sc := bufio.NewScanner(existing)
		sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
		for sc.Scan() {
			line := sc.Bytes()
			var e journalEntry
			var frame journalFrame
			if err := json.Unmarshal(line, &frame); err == nil && len(frame.Payload) > 0 {
				if crc32.Checksum(frame.Payload, journalCRC32CTable) != frame.CRC32C {
					// Reject corrupted WAL line failing Castagnoli CRC32C verification.
					continue
				}
				if err := json.Unmarshal(frame.Payload, &e); err != nil {
					continue
				}
			} else if err := json.Unmarshal(line, &e); err != nil {
				// Ignore truncated tail line from abrupt power loss or SIGKILL.
				continue
			}
			switch e.Kind {
			case "header":
				if e.Header != nil && e.Header.RepoID == expectedHeader.RepoID {
					j.Header = *e.Header
					resumed = true
				}
			case "file":
				if resumed && e.Path != "" && e.Node != nil {
					j.Files[e.Path] = e.Node
				}
			case "pack":
				if resumed && e.PackID != nil {
					j.Packs[*e.PackID] = e.PackLen
				}
			case "upload_session":
				if resumed && e.Session != nil {
					j.UploadTokens[e.Session.PackTempID] = *e.Session
				}
			}
		}
		_ = existing.Close()
	}

	flags := os.O_CREATE | os.O_WRONLY | os.O_APPEND
	if !resumed {
		j.Files = make(map[string]*data.Node, 4096)
		j.Packs = make(map[restic.ID]int64, 512)
		j.UploadTokens = make(map[string]UploadSessionState, 16)
		flags = os.O_CREATE | os.O_WRONLY | os.O_TRUNC
	}
	f, err := os.OpenFile(path, flags, 0600)
	if err != nil {
		return nil, false, fmt.Errorf("resume journal open %q: %w", path, err)
	}
	j.file = f

	if !resumed {
		j.Header.Version = 1
		if j.Header.StartedAt.IsZero() {
			j.Header.StartedAt = time.Now()
		}
		if err := j.appendLocked(journalEntry{Kind: "header", Header: &j.Header}); err != nil {
			_ = f.Close()
			return nil, false, err
		}
	}

	return j, resumed, nil
}

func (j *ResumeJournal) appendLocked(entry journalEntry) error {
	payload, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	frame := journalFrame{
		CRC32C:  crc32.Checksum(payload, journalCRC32CTable),
		Payload: payload,
	}
	b, err := json.Marshal(frame)
	if err != nil {
		return err
	}
	if _, err := j.file.Write(append(b, '\n')); err != nil {
		return err
	}
	return nil
}

// SetAPFSSnapshotName binds the pinned APFS local snapshot name to this WAL and fsyncs
// an updated header record so a subsequent --resume re-mounts the exact same snapshot.
func (j *ResumeJournal) SetAPFSSnapshotName(name string) error {
	if j == nil || name == "" {
		return nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.Header.APFSSnapshotName = name
	if err := j.appendLocked(journalEntry{Kind: "header", Header: &j.Header}); err != nil {
		return err
	}
	return j.file.Sync()
}

// LookupCompletedFile returns a previously archived Node from the same APFS snapshot.
func (j *ResumeJournal) LookupCompletedFile(snPath string) (*data.Node, bool) {
	if j == nil {
		return nil, false
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	n, ok := j.Files[snPath]
	return n, ok
}

// RecordCompletedFile checkpoints a fully uploaded file node to the WAL.
func (j *ResumeJournal) RecordCompletedFile(snPath string, node *data.Node) error {
	if j == nil {
		return nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.Files[snPath] = node
	return j.appendLocked(journalEntry{Kind: "file", Path: snPath, Node: node})
}

// RecordCommittedPack records an immutable pack flushed to the remote backend and fsyncs.
func (j *ResumeJournal) RecordCommittedPack(packID restic.ID, length int64) error {
	if j == nil {
		return nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.Packs[packID] = length
	if err := j.appendLocked(journalEntry{Kind: "pack", PackID: &packID, PackLen: length}); err != nil {
		return err
	}
	return j.file.Sync()
}

// RecordUploadSession saves an active Box/OneDrive upload session cursor for mid-pack resume.
func (j *ResumeJournal) RecordUploadSession(state UploadSessionState) error {
	if j == nil {
		return nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.UploadTokens[state.PackTempID] = state
	return j.appendLocked(journalEntry{Kind: "upload_session", Session: &state})
}

// CloseAndRemove removes the WAL once the final restic snapshot object is durably committed.
func (j *ResumeJournal) CloseAndRemove() error {
	if j == nil {
		return nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.file != nil {
		_ = j.file.Sync()
		_ = j.file.Close()
		j.file = nil
	}
	return os.Remove(j.path)
}

// FlushAndKeep preserves the WAL on disk when a backup is interrupted so the next run resumes.
func (j *ResumeJournal) FlushAndKeep() error {
	if j == nil {
		return nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.file != nil {
		_ = j.file.Sync()
		err := j.file.Close()
		j.file = nil
		return err
	}
	return nil
}
