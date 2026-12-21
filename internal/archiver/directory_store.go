package archiver

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/restic/restic/internal/data"
	"github.com/restic/restic/internal/repository/crypto"
)

// New APFS jobs retain the v4 identity/lock protocol. The only additional
// WAL field identifies a private, job-specific sidecar. An older reader can
// safely walk the same pinned source without using the optimization.
type checkpointDB interface {
	get([32]byte) ([]byte, error)
	update(map[[32]byte][]byte) error
	close() error
}

var openCheckpointDB func(string, bool) (checkpointDB, error)

type directoryStore struct {
	mu      sync.Mutex
	path    string
	db      checkpointDB
	key     *crypto.Key
	scope   [32]byte
	resumed bool
	pending map[string]*checkpointRecord // nil = remove in the same transaction as the parent
	bytes   int
	since   time.Time
	failure error
}

type checkpointRecord struct {
	source  string
	inode   uint64
	summary []byte
	file    *data.Node
}

const (
	checkpointBatchSize  = 4 << 20
	checkpointBatchItems = 8192
	checkpointBatchAge   = 2 * time.Second
)

// EnableDirectoryCheckpoints must run after BindSnapshot and before workers
// start. Never convert, compact or overwrite an existing per-file journal.
func (j *ResumeJournal) EnableDirectoryCheckpoints(key *crypto.Key, resumed bool) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.stateLock == nil || j.snapshotDevice == 0 || j.directories != nil || key == nil || !key.Valid() {
		return errors.New("invalid directory checkpoint binding")
	}
	h := j.Header
	if resumed && h.DirectoryStore == "" {
		return nil
	}
	if openCheckpointDB == nil {
		if resumed {
			return errors.New("directory checkpoints unsupported on this platform")
		}
		return nil
	}
	if !resumed {
		if h.DirectoryStore != "" || len(j.files) != 0 {
			return errors.New("cannot replace an existing checkpoint")
		}
		var id [16]byte
		if _, err := rand.Read(id[:]); err != nil {
			return err
		}
		h.DirectoryStore = hex.EncodeToString(id[:])
	}
	id, err := hex.DecodeString(h.DirectoryStore)
	if err != nil || len(id) != 16 {
		return errors.New("invalid directory checkpoint identifier")
	}
	raw, err := json.Marshal(h)
	if err != nil {
		return err
	}
	d := &directoryStore{path: j.path + ".dirs-" + h.DirectoryStore, key: key, resumed: resumed, scope: sha256.Sum256(raw), pending: make(map[string]*checkpointRecord), since: time.Now()}
	if resumed {
		st, err := os.Lstat(d.path)
		if err != nil {
			return err
		}
		if !st.Mode().IsRegular() || st.Size() == 0 {
			return errors.New("invalid directory checkpoint file")
		}
	} else {
		f, err := os.OpenFile(d.path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
		if err != nil {
			return err
		}
		if err = f.Close(); err != nil {
			return err
		}
	}
	d.db, err = openCheckpointDB(d.path, resumed)
	if err != nil {
		return fmt.Errorf("open directory checkpoints: %w", err)
	}
	// Authenticate the store identity before accepting even an empty database.
	const marker = "restic-directory-store-v1"
	if resumed {
		raw, err := d.read("")
		if err != nil || string(raw) != marker {
			_ = d.db.close()
			return errors.New("directory checkpoint identity or authentication mismatch")
		}
	} else {
		err = d.db.update(map[[32]byte][]byte{d.index(""): d.seal("", []byte(marker))})
		if err == nil {
			err = j.appendLocked(journalEntry{Kind: "header", Header: &h})
		}
		if err == nil {
			err = j.file.Sync()
		}
		if err != nil {
			_ = d.db.close()
			return err
		}
		j.Header = h
	}
	j.directories = d
	return nil
}

func (j *ResumeJournal) HasDirectoryCheckpoints() bool { return j != nil && j.directories != nil }

// Keys are lookup hints only. The authenticated plaintext includes the
// domain, job, exact byte path and source mapping (also for non-UTF8 names).
func (d *directoryStore) index(path string) [32]byte {
	return sha256.Sum256(append(d.scope[:len(d.scope):len(d.scope)], path...))
}
func (d *directoryStore) prefix(path string) []byte {
	p := append([]byte("restic-directory-checkpoint-v1\x00"), d.scope[:]...)
	p = binary.LittleEndian.AppendUint32(p, uint32(len(path)))
	return append(p, path...)
}
func (d *directoryStore) seal(path string, body []byte) []byte {
	nonce := crypto.NewRandomNonce()
	return d.key.Seal(nonce, nonce, append(d.prefix(path), body...), nil)
}
func (d *directoryStore) read(path string) ([]byte, error) {
	raw, err := d.db.get(d.index(path))
	if err != nil || len(raw) < d.key.NonceSize()+d.key.Overhead() {
		return nil, err
	}
	n := d.key.NonceSize()
	plain, err := d.key.Open(nil, raw[:n], raw[n:], nil)
	if err != nil {
		return nil, nil
	}
	body, ok := bytes.CutPrefix(plain, d.prefix(path))
	if !ok {
		return nil, nil
	}
	return body, nil
}

func (r *checkpointRecord) encode() ([]byte, error) {
	b := binary.LittleEndian.AppendUint32(nil, uint32(len(r.source)))
	b = append(b, r.source...)
	if r.file != nil {
		raw, err := json.Marshal(r.file)
		return append(append(b, 'f'), raw...), err
	}
	b = binary.LittleEndian.AppendUint64(append(b, 'd'), r.inode)
	return append(b, r.summary...), nil
}

func (d *directoryStore) lookup(path, source string) *checkpointRecord {
	if r, ok := d.pending[path]; ok {
		if r != nil && r.source == source {
			return r
		}
		return nil
	}
	raw, err := d.read(path)
	if err != nil {
		d.failure = err
		return nil
	}
	if len(raw) < 5 || uint64(binary.LittleEndian.Uint32(raw)) != uint64(len(source)) || len(raw) < 5+len(source) || string(raw[4:4+len(source)]) != source {
		return nil
	}
	raw = raw[4+len(source):]
	switch raw[0] {
	case 'f':
		var node data.Node
		if json.Unmarshal(raw[1:], &node) == nil && node.Type == data.NodeTypeFile {
			return &checkpointRecord{source: source, file: &node}
		}
	case 'd':
		if len(raw) >= 9 {
			return &checkpointRecord{source: source, inode: binary.LittleEndian.Uint64(raw[1:]), summary: raw[9:]}
		}
	}
	return nil
}

func (d *directoryStore) file(path, source string) (*data.Node, bool) {
	if !d.resumed {
		return nil, false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	r := d.lookup(path, source)
	if r == nil || r.file == nil {
		return nil, false
	}
	return r.file, true
}

// Completed nodes are immutable. Defer encoding until commit so ordinary
// short-lived file records disappear when their directory finishes.
func (d *directoryStore) recordFile(path, source string, n *data.Node) error {
	if path == "" || n.Type != data.NodeTypeFile || n.Error != "" {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.failure != nil {
		return d.failure
	}
	d.pending[path] = &checkpointRecord{source: source, file: n}
	d.bytes += len(path) + len(source) + 512 + len(n.Content)*32
	for _, a := range n.ExtendedAttributes {
		d.bytes += len(a.Value)
	}
	for _, v := range n.GenericAttributes {
		d.bytes += len(v)
	}
	return d.maybeFlush()
}

func (d *directoryStore) maybeFlush() error {
	if d.bytes >= checkpointBatchSize || len(d.pending) >= checkpointBatchItems || time.Since(d.since) >= checkpointBatchAge {
		return d.flush()
	}
	return d.failure
}

func (d *directoryStore) flush() error {
	if d.failure != nil || len(d.pending) == 0 {
		return d.failure
	}
	batch := make(map[[32]byte][]byte, len(d.pending))
	for path, r := range d.pending {
		k := d.index(path)
		if r == nil {
			batch[k] = nil
			continue
		}
		raw, err := r.encode()
		if err != nil {
			d.failure = err
			return err
		}
		batch[k] = d.seal(path, raw)
	}
	d.failure = d.db.update(batch)
	clear(d.pending)
	d.bytes = 0
	d.since = time.Now()
	return d.failure
}
func (d *directoryStore) close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return errors.Join(d.flush(), d.db.close())
}
