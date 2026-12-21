package archiver

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"hash/maphash"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/restic/restic/internal/data"
	"github.com/restic/restic/internal/lockfile"
	"github.com/restic/restic/internal/restic"
)

var journalCRC32CTable = crc32.MakeTable(crc32.Castagnoli)

// ResumeJournal persists completed file nodes bound to a verified APFS UUID.
// Pack and provider upload-session record types are reserved metadata; the rclone
// transport does not implement cross-process multipart upload continuation.
type ResumeJournal struct {
	directories        *directoryStore
	mu                 sync.RWMutex
	path               string
	file               *os.File
	stateLock          *os.File
	Header             ResumeHeader
	files              map[uint64]journalLocation
	seed               maphash.Seed
	end                int64
	needsSeparator     bool
	Packs              map[restic.ID]int64
	UploadTokens       map[string]UploadSessionState
	activeSnapshotName string
	activeSnapshotUUID string
	snapshotDevice     uint64
}

type ResumeHeader struct {
	DirectoryStore     string    `json:"directory_store,omitempty"`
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

// The WAL itself is the node store. A hash is only a hint: lookup checks
// the full archive and source paths after reading and verifying the frame.
type journalLocation struct {
	offset int64
	size   int
}

func (j *ResumeJournal) FileCount() int {
	j.mu.RLock()
	defer j.mu.RUnlock()
	return len(j.files)
}

// Avoid copying and parsing the entire payload twice for frames produced by
// appendLocked. Other JSON layouts still go through the regular decoder.
func journalPayload(line []byte) []byte {
	if body, ok := bytes.CutPrefix(line, []byte(`{"crc32c":`)); ok {
		sum, tail, found := bytes.Cut(body, []byte(`,"payload":`))
		payload, closed := bytes.CutSuffix(tail, []byte("}"))
		if found && closed && len(sum) <= 10 {
			if n, err := strconv.ParseUint(string(sum), 10, 32); err == nil && uint32(n) == crc32.Checksum(payload, journalCRC32CTable) {
				return payload
			}
		}
	}
	var f journalFrame
	if json.Unmarshal(line, &f) != nil || crc32.Checksum(f.Payload, journalCRC32CTable) != f.CRC32C {
		return nil
	}
	return f.Payload
}

// Most paths need no JSON unescaping. Defer decoding the node (potentially
// millions of chunk IDs) until the archiver asks for that specific file.
func (j *ResumeJournal) indexFrame(line []byte, loc journalLocation, expected ResumeHeader, resumed bool) bool {
	payload := journalPayload(line)
	if len(payload) == 0 {
		return resumed
	}
	if rest, ok := bytes.CutPrefix(payload, []byte(`{"kind":"file","path":"`)); ok {
		if !resumed {
			return false
		}
		if end := bytes.IndexAny(rest, "\\\""); end > 0 && rest[end] == '"' {
			j.files[maphash.Bytes(j.seed, rest[:end])] = loc
			return true
		}
	}
	// Escaped paths and alternate JSON layouts still need unescaping, but
	// decoding their full node during replay would defeat lazy loading.
	var e struct {
		Kind, Path string
		Header     *ResumeHeader
		PackID     *restic.ID `json:"pack_id"`
		PackLen    int64      `json:"pack_len"`
		Session    *UploadSessionState
	}
	if json.Unmarshal(payload, &e) != nil {
		return resumed
	}
	switch e.Kind {
	case "header":
		h := e.Header
		valid := h != nil && h.Version == 4 && h.APFSSnapshotUUID != "" && h.APFSSnapshotName != "" &&
			h.RepoID == expected.RepoID && h.Selection == expected.Selection &&
			(expected.VolumePath == "" || h.VolumePath == expected.VolumePath)
		if !valid || !resumed || j.Header.APFSSnapshotName != h.APFSSnapshotName || j.Header.APFSSnapshotUUID != h.APFSSnapshotUUID || j.Header.VolumePath != h.VolumePath {
			clear(j.files)
			clear(j.Packs)
			clear(j.UploadTokens)
		}
		j.Header = expected
		if valid {
			j.Header = *h
		}
		return valid
	case "file":
		if resumed && e.Path != "" {
			j.files[maphash.String(j.seed, e.Path)] = loc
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
	return resumed
}

// OpenResumeJournal loads an existing WAL checkpoint journal or initializes a new one.
func OpenResumeJournal(path string, expectedHeader ResumeHeader) (*ResumeJournal, bool, error) {
	return openResumeJournal(path, expectedHeader, false)
}

// OpenExistingResumeJournal refuses to replace a missing or incompatible WAL.
func OpenExistingResumeJournal(path string, expectedHeader ResumeHeader) (*ResumeJournal, bool, error) {
	return openResumeJournal(path, expectedHeader, true)
}

func openResumeJournal(path string, expectedHeader ResumeHeader, requireExisting bool) (*ResumeJournal, bool, error) {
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
		if !opened {
			_ = stateLock.Close()
		}
	}()
	if fi, err := os.Lstat(path); err == nil && !fi.Mode().IsRegular() {
		return nil, false, fmt.Errorf("resume journal must be a regular file: %q", path)
	} else if err != nil && !os.IsNotExist(err) {
		return nil, false, err
	}
	j := &ResumeJournal{
		stateLock:    stateLock,
		path:         path,
		Header:       expectedHeader,
		files:        make(map[uint64]journalLocation, 4096),
		seed:         maphash.MakeSeed(),
		Packs:        make(map[restic.ID]int64, 512),
		UploadTokens: make(map[string]UploadSessionState, 16),
	}

	flags := os.O_RDWR | os.O_APPEND
	if !requireExisting {
		flags |= os.O_CREATE
	}
	f, err := os.OpenFile(path, flags, 0600)
	if err != nil {
		return nil, false, fmt.Errorf("resume journal open %q: %w", path, err)
	}
	defer func() {
		if !opened {
			_ = f.Close()
		}
	}()
	j.file = f
	resumed, err := j.replay(f, expectedHeader)
	if err != nil {
		return nil, false, err
	}
	if !resumed {
		if requireExisting {
			return nil, false, fmt.Errorf("no compatible snapshot checkpoint in %q; journal left intact", path)
		}
		if err := f.Truncate(0); err != nil {
			return nil, false, err
		}
		j.end = 0
		j.needsSeparator = false
		j.Header.Version = 4
		if j.Header.StartedAt.IsZero() {
			j.Header.StartedAt = time.Now()
		}
		if err := j.appendLocked(journalEntry{Kind: "header", Header: &j.Header}); err != nil {
			return nil, false, err
		}
	}

	opened = true
	return j, resumed, nil
}

// replay indexes byte offsets without modifying the WAL. ReadSlice borrows
// the buffer for ordinary records. Only oversized records need a separate copy.
func (j *ResumeJournal) replay(r io.Reader, expected ResumeHeader) (bool, error) {
	br := bufio.NewReaderSize(r, 256*1024)
	resumed := false
	for {
		line, err := br.ReadSlice('\n')
		if err == bufio.ErrBufferFull {
			buf := append([]byte(nil), line...)
			for err == bufio.ErrBufferFull {
				line, err = br.ReadSlice('\n')
				buf = append(buf, line...)
			}
			line = buf
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return false, err
		}
		trimmed := bytes.TrimRight(line, "\r\n")
		if len(trimmed) > 0 {
			resumed = j.indexFrame(trimmed, journalLocation{j.end, len(trimmed)}, expected, resumed)
		}
		j.end += int64(len(line))
		if err != nil {
			j.needsSeparator = len(line) != 0
			return resumed, nil
		}
	}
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
	// A torn tail (including a short write in this process) must never
	// swallow the next frame. Defer the separator until an actual append.
	if j.needsSeparator {
		n, err := j.file.WriteString("\n")
		j.end += int64(n)
		if err != nil {
			return err
		}
		j.needsSeparator = false
	}
	loc := journalLocation{j.end, len(b) - 1}
	n, err := j.file.Write(b)
	j.end += int64(n)
	j.needsSeparator = n > 0 && n < len(b)
	if err == nil && n != len(b) {
		err = io.ErrShortWrite
	}
	if err == nil && entry.Kind == "file" {
		j.files[maphash.String(j.seed, entry.Path)] = loc
	}
	return err
}

// SetAPFSSnapshotIdentity durably binds this WAL to a persistent APFS UUID.
// Neither a snapshot name nor a mount device number alone is sufficient.
func (j *ResumeJournal) SetAPFSSnapshotIdentity(name, uuid string) error {
	if j == nil {
		return nil
	}
	if name == "" || uuid == "" {
		return fmt.Errorf("missing snapshot identity")
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.Header.APFSSnapshotName != "" && (j.Header.APFSSnapshotName != name || j.Header.APFSSnapshotUUID != uuid) {
		return fmt.Errorf("cannot change the immutable source of an existing journal")
	}
	next := j.Header
	next.APFSSnapshotName = name
	next.APFSSnapshotUUID = uuid
	if err := j.appendLocked(journalEntry{Kind: "header", Header: &next}); err != nil {
		return err
	}
	if err := j.file.Sync(); err != nil {
		return err
	}
	j.Header = next
	return nil
}

// BindSnapshot accepts only the persistent identity already stored in the WAL.
func (j *ResumeJournal) BindSnapshot(name, uuid string, deviceID uint64) error {
	if j == nil {
		return nil
	}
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
	j.mu.RLock()
	defer j.mu.RUnlock()
	if j.activeSnapshotName == "" || j.activeSnapshotUUID == "" || j.Header.APFSSnapshotName != j.activeSnapshotName || j.Header.APFSSnapshotUUID != j.activeSnapshotUUID {
		return nil, false
	}
	if j.snapshotDevice == 0 || fileDeviceID != j.snapshotDevice {
		return nil, false
	}
	if j.directories != nil {
		return j.directories.file(snPath, absSourcePath)
	}
	loc, ok := j.files[maphash.String(j.seed, snPath)]
	if !ok || j.file == nil {
		return nil, false
	}
	line := make([]byte, loc.size)
	if _, err := j.file.ReadAt(line, loc.offset); err != nil {
		return nil, false
	}
	var e journalEntry
	if json.Unmarshal(journalPayload(line), &e) != nil || e.Kind != "file" || e.Path != snPath || e.SourcePath != absSourcePath || e.Node == nil || e.Node.Type != data.NodeTypeFile {
		return nil, false
	}
	return e.Node, true
}

// RecordCompletedFile checkpoints a fully uploaded file node to the WAL only when it was
// read from the bound immutable APFS snapshot.
func (j *ResumeJournal) RecordCompletedFile(snPath, absSourcePath string, fileDeviceID uint64, node *data.Node) error {
	if j == nil || node == nil || absSourcePath == "" {
		return nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.activeSnapshotName == "" || j.activeSnapshotUUID == "" || j.Header.APFSSnapshotName != j.activeSnapshotName || j.Header.APFSSnapshotUUID != j.activeSnapshotUUID {
		return nil
	}
	if j.snapshotDevice == 0 || fileDeviceID != j.snapshotDevice {
		return nil
	}
	if j.directories != nil {
		return j.directories.recordFile(snPath, absSourcePath, node)
	}
	return j.appendLocked(journalEntry{Kind: "file", Path: snPath, SourcePath: absSourcePath, Node: node})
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
	if j == nil {
		return nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.stateLock == nil {
		return nil
	}
	var err error
	if j.directories != nil {
		err = j.directories.close()
	}
	if j.file != nil {
		err = errors.Join(err, j.file.Sync(), j.file.Close())
		j.file = nil
	}
	if remove && err == nil {
		err = os.Remove(j.path)
		if os.IsNotExist(err) {
			err = nil
		}
	}
	if remove && err == nil && j.directories != nil {
		err = os.Remove(j.directories.path)
	}
	err = errors.Join(err, j.stateLock.Close())
	j.stateLock = nil
	j.activeSnapshotName = ""
	j.snapshotDevice = 0
	return err
}
