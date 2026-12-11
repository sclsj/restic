package archiver

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"fmt"
	"hash/crc32"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/restic/restic/internal/data"
	"github.com/restic/restic/internal/lockfile"
	"github.com/restic/restic/internal/restic"
)

var journalCRC32CTable = crc32.MakeTable(crc32.Castagnoli)

// ResumeJournal persists completed file nodes, committed packs, and in-flight
// cloud provider upload sessions (Box chunked session IDs / OneDrive Graph uploadUrls)
// bound to a pinned APFS snapshot name so an interrupted initial or incremental backup
// resumes from the exact checkpoint instead of restarting from byte 0.
type ResumeJournal struct {
	mu                 sync.Mutex
	path               string
	file               *os.File
	stateLock          *os.File
	Header             ResumeHeader
	Files              map[string]*data.Node
	FileSources        map[string]string
	Packs              map[restic.ID]int64
	UploadTokens       map[string]UploadSessionState
	activeSnapshotName string
	activeSnapshotUUID string
	snapshotDevice     uint64
}

type ResumeHeader struct {
	Version            int       `json:"version"`
	RepoID             string    `json:"repo_id"`
	Selection          string    `json:"selection,omitempty"`
	APFSSnapshotName   string    `json:"apfs_snapshot_name"`
	APFSSnapshotUUID   string    `json:"apfs_snapshot_uuid,omitempty"`
	VolumePath         string    `json:"volume_path"`
	FSEventsCursor     uint64    `json:"fsevents_cursor,omitempty"`
	FSEventsVolumeUUID string    `json:"fsevents_volume_uuid,omitempty"`
	StartedAt          time.Time `json:"started_at"`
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
	Kind       string              `json:"kind"` // "header", "file", "pack", "upload_session"
	Header     *ResumeHeader       `json:"header,omitempty"`
	Path       string              `json:"path,omitempty"`
	SourcePath string              `json:"source_path,omitempty"`
	Node       *data.Node          `json:"node,omitempty"`
	PackID     *restic.ID          `json:"pack_id,omitempty"`
	PackLen    int64               `json:"pack_len,omitempty"`
	Session    *UploadSessionState `json:"session,omitempty"`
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

	// A stable sidecar inode survives WAL deletion and serializes read, append,
	// truncate and removal across independent processes.
	stateLock, err := lockfile.Acquire(path + ".lock")
	if err != nil {
		return nil, false, err
	}
	opened := false
	defer func() {
		if !opened { _ = stateLock.Close() }
	}()
	if fi, err := os.Lstat(path); err == nil && !fi.Mode().IsRegular() {
		return nil, false, fmt.Errorf("resume journal must be a regular file: %q", path)
	} else if err != nil && !os.IsNotExist(err) {
		return nil, false, err
	}
	j := &ResumeJournal{
		stateLock: stateLock,
		path:         path,
		Header:       expectedHeader,
		Files:        make(map[string]*data.Node, 4096),
		FileSources:  make(map[string]string, 4096),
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
			} else {
				// Old unframed records and torn frames cannot certify a source.
				continue
			}
			switch e.Kind {
			case "header":
				// Only resume WALs bound to the same repository and a non-empty immutable
				// APFS snapshot (never reuse file entries recorded on a mutable live filesystem).
				if e.Header != nil &&
					e.Header.Version == 3 &&
					e.Header.APFSSnapshotUUID != "" &&
					e.Header.RepoID == expectedHeader.RepoID &&
					e.Header.Selection == expectedHeader.Selection &&
					e.Header.APFSSnapshotName != "" &&
					(expectedHeader.VolumePath == "" || e.Header.VolumePath == "" || e.Header.VolumePath == expectedHeader.VolumePath) {
					if !resumed || j.Header.APFSSnapshotName != e.Header.APFSSnapshotName || j.Header.APFSSnapshotUUID != e.Header.APFSSnapshotUUID || j.Header.VolumePath != e.Header.VolumePath {
						clear(j.Files); clear(j.FileSources); clear(j.Packs); clear(j.UploadTokens)
					}
					j.Header = *e.Header
					resumed = true
				} else {
					resumed = false
					j.Header = expectedHeader
					clear(j.Files); clear(j.FileSources); clear(j.Packs); clear(j.UploadTokens)
				}
			case "file":
				if resumed && e.Path != "" && e.Node != nil {
					j.Files[e.Path] = e.Node
					if e.SourcePath != "" {
						j.FileSources[e.Path] = e.SourcePath
					}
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
		scanErr := sc.Err()
		_ = existing.Close()
		if scanErr != nil { return nil, false, scanErr }
	} else if !os.IsNotExist(err) {
		return nil, false, err
	}

	flags := os.O_CREATE | os.O_WRONLY | os.O_APPEND
	if !resumed {
		j.Files = make(map[string]*data.Node, 4096)
		j.FileSources = make(map[string]string, 4096)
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
		j.Header.Version = 3
		if j.Header.StartedAt.IsZero() {
			j.Header.StartedAt = time.Now()
		}
		if err := j.appendLocked(journalEntry{Kind: "header", Header: &j.Header}); err != nil {
			_ = f.Close()
			return nil, false, err
		}
	} else {
		// Separate the next frame from a possibly torn final line.
		if _, err := f.WriteString("\n"); err != nil { _ = f.Close(); return nil, false, err }
	}

	opened = true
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
	if j.file == nil || j.stateLock == nil {
		return fmt.Errorf("resume journal is closed")
	}
	b = append(b, '\n')
	n, err := j.file.Write(b)
	if err == nil && n != len(b) { err = io.ErrShortWrite }
	return err
}

// SetAPFSSnapshotIdentity durably binds this WAL to a persistent APFS UUID.
// Neither a snapshot name nor a mount device number alone is sufficient.
func (j *ResumeJournal) SetAPFSSnapshotIdentity(name, uuid string) error {
	if j == nil { return nil }
	if name == "" || uuid == "" { return fmt.Errorf("missing snapshot identity") }
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.Header.APFSSnapshotName != "" && (j.Header.APFSSnapshotName != name || j.Header.APFSSnapshotUUID != uuid) {
		return fmt.Errorf("cannot change the immutable source of an existing journal")
	}
	next := j.Header
	next.APFSSnapshotName = name
	next.APFSSnapshotUUID = uuid
	if err := j.appendLocked(journalEntry{Kind:"header", Header:&next}); err != nil { return err }
	if err := j.file.Sync(); err != nil { return err }
	j.Header = next
	return nil
}

// BindSnapshot accepts only the persistent identity already stored in the WAL.
func (j *ResumeJournal) BindSnapshot(name, uuid string, deviceID uint64) error {
	if j == nil { return nil }
	j.mu.Lock()
	defer j.mu.Unlock()
	j.activeSnapshotName = ""
	j.activeSnapshotUUID = ""
	j.snapshotDevice = 0
	if j.stateLock == nil || name == "" || uuid == "" || deviceID == 0 ||
		j.Header.APFSSnapshotName != name || j.Header.APFSSnapshotUUID != uuid {
		return fmt.Errorf("resume journal source identity mismatch")
	}
	j.activeSnapshotName = name
	j.activeSnapshotUUID = uuid
	j.snapshotDevice = deviceID
	return nil
}

// SetFSEventsBoundary persists the conservative pre-snapshot FSEvents EventID and volume UUID
// in the WAL header so a resumed APFS backup never records a cursor newer than its snapshot.
func (j *ResumeJournal) SetFSEventsBoundary(cursor uint64, volUUID string) error {
	if j == nil {
		return nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.Header.FSEventsCursor = cursor
	if volUUID != "" {
		j.Header.FSEventsVolumeUUID = volUUID
	}
	if err := j.appendLocked(journalEntry{Kind: "header", Header: &j.Header}); err != nil {
		return err
	}
	return j.file.Sync()
}

// LookupCompletedFile returns a previously archived Node ONLY when the journal is bound to
// the same active immutable APFS snapshot, the opened file resides on that snapshot's kernel
// device, and its canonical source path matches the recorded path.
func (j *ResumeJournal) LookupCompletedFile(snPath, absSourcePath string, fileDeviceID uint64) (*data.Node, bool) {
	if j == nil || absSourcePath == "" {
		return nil, false
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.activeSnapshotName == "" || j.activeSnapshotUUID == "" || j.Header.APFSSnapshotName != j.activeSnapshotName || j.Header.APFSSnapshotUUID != j.activeSnapshotUUID {
		return nil, false
	}
	if j.snapshotDevice == 0 || fileDeviceID != j.snapshotDevice {
		return nil, false
	}
	n, ok := j.Files[snPath]
	if !ok || n == nil {
		return nil, false
	}
	recordedSrc, hasSrc := j.FileSources[snPath]
	if !hasSrc || recordedSrc != absSourcePath {
		return nil, false
	}
	return n, true
}

// RecordCompletedFile checkpoints a fully uploaded file node to the WAL only when it was
// read from the bound immutable APFS snapshot.
func (j *ResumeJournal) RecordCompletedFile(snPath, absSourcePath string, node *data.Node) error {
	if j == nil || node == nil || absSourcePath == "" {
		return nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.activeSnapshotName == "" || j.activeSnapshotUUID == "" || j.Header.APFSSnapshotName != j.activeSnapshotName || j.Header.APFSSnapshotUUID != j.activeSnapshotUUID {
		return nil
	}
	if j.snapshotDevice == 0 || node.DeviceID != j.snapshotDevice {
		return nil
	}
	if err := j.appendLocked(journalEntry{Kind: "file", Path: snPath, SourcePath: absSourcePath, Node: node}); err != nil { return err }
	j.Files[snPath] = node
	j.FileSources[snPath] = absSourcePath
	return nil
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

// CloseAndRemove removes the WAL only while this process still owns its lock.
func (j *ResumeJournal) CloseAndRemove() error {
	return j.close(true)
}

// FlushAndKeep releases the process lock without removing an interrupted WAL.
func (j *ResumeJournal) FlushAndKeep() error {
	return j.close(false)
}

func (j *ResumeJournal) close(remove bool) error {
	if j == nil { return nil }
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.stateLock == nil { return nil }
	var err error
	if j.file != nil {
		err = errors.Join(j.file.Sync(), j.file.Close())
		j.file = nil
	}
	if remove && err == nil {
		err = os.Remove(j.path)
		if os.IsNotExist(err) { err = nil }
	}
	err = errors.Join(err, j.stateLock.Close())
	j.stateLock = nil
	j.activeSnapshotName = ""
	j.snapshotDevice = 0
	return err
}
