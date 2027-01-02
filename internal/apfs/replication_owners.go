package apfs

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"sync"
)

// The published restic tree supplies every selected path and inode. The
// sidecar holds only exceptions to identity mapping and hard-link aliases,
// one (stream, inode, path digest) row per name. Never persist file payloads.
type OwnerSeal struct {
	Digest      [32]byte
	Files, Rows uint64
}

type OwnerIndex struct {
	mu                         sync.Mutex
	path                       string
	tmp                        *os.File
	out                        *bufio.Writer
	hash                       hash.Hash
	err                        error
	Files, Rows, Missing, Hits uint64
	changes                    *ReplicationChanges
}

const maxOwners = 32 << 20

func StageOwners(path string, changes *ReplicationChanges) (*OwnerIndex, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".replication-owners-")
	if err != nil {
		return nil, err
	}
	h := sha256.New()
	return &OwnerIndex{path: path, tmp: f, hash: h, out: bufio.NewWriterSize(io.MultiWriter(f, h), 256<<10), changes: changes}, nil
}

// Called only for selected regular files on the normal guarded traversal.
// Always check the current stream, even when its inode never appeared in
// the delta. Missing samples force a file read and prevent index publication.
func (o *OwnerIndex) Observe(file any, path string, inode, links uint64) bool {
	f, ok := file.(interface{ ReplicationStream(uint64) uint64 })
	var sid uint64
	if ok {
		sid = f.ReplicationStream(inode)
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.Files++
	if sid == 0 || inode == 0 || path == "" || links == 0 {
		o.Missing++
		return true
	}
	if (sid != inode || links != 1) && o.err == nil {
		if o.Rows >= maxOwners {
			o.err = errors.New("owner row budget exceeded")
			return true
		}
		var row [32]byte
		binary.LittleEndian.PutUint64(row[:], sid)
		binary.LittleEndian.PutUint64(row[8:], inode)
		digest := sha256.Sum256([]byte(path))
		copy(row[16:], digest[:16])
		_, o.err = o.out.Write(row[:])
		o.Rows++
	}
	if o.changes == nil || o.err != nil {
		return true
	}
	if o.changes.Contains(sid) || (inode != sid && o.changes.Contains(inode)) {
		o.Hits++
		return true
	}
	return false
}

func (o *OwnerIndex) Abort() {
	if o.tmp != nil {
		_ = o.tmp.Close()
		_ = os.Remove(o.tmp.Name())
		o.tmp = nil
	}
}

// Commit only after a complete archive and source revalidation. The caller
// authenticates this seal LAST. Crash between renames yields a cache miss.
func (o *OwnerIndex) Commit(ctx context.Context, expected uint64) (OwnerSeal, error) {
	var s OwnerSeal
	if o.err != nil {
		return s, o.err
	}
	if o.tmp == nil || o.Files != expected || o.Missing != 0 || o.Rows > expected {
		return s, fmt.Errorf("incomplete APFS owner index: files=%d expected=%d missing=%d", o.Files, expected, o.Missing)
	}
	if err := o.out.Flush(); err != nil {
		return s, err
	}
	if err := o.tmp.Sync(); err != nil {
		return s, err
	}
	if err := o.tmp.Close(); err != nil {
		return s, err
	}
	if err := ctx.Err(); err != nil {
		return s, err
	}
	if err := os.Rename(o.tmp.Name(), o.path); err != nil {
		return s, err
	}
	o.tmp = nil
	s.Files, s.Rows = o.Files, o.Rows
	copy(s.Digest[:], o.hash.Sum(nil))
	return s, nil
}

// Sequential reverse join. The base set is immutable until every row and
// the authenticated digest have been checked. No pathname syscall per ID.
func (p *ReplicationChanges) JoinOwners(ctx context.Context, path string, s OwnerSeal) error {
	if s.Rows > maxOwners || s.Rows > s.Files {
		return errors.New("invalid owner counts")
	}
	l, e := os.Lstat(path)
	if e != nil {
		return e
	}
	if !l.Mode().IsRegular() || l.Size() != int64(s.Rows*32) {
		return errors.New("invalid owner file")
	}
	f, e := os.Open(path)
	if e != nil {
		return e
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil || !os.SameFile(l, st) {
		return errors.New("owner file replaced")
	}
	h := sha256.New()
	in := bufio.NewReaderSize(io.TeeReader(io.LimitReader(f, l.Size()+1), h), 256<<10)
	var row [32]byte
	var extra []uint64
	for i := uint64(0); i < s.Rows; i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := io.ReadFull(in, row[:]); err != nil {
			return err
		}
		sid, ino := binary.LittleEndian.Uint64(row[:]), binary.LittleEndian.Uint64(row[8:])
		if sid == 0 || ino == 0 {
			return errors.New("bad owner identity")
		}
		if sid != ino && p.Contains(sid) {
			if len(p.ids)+len(extra) >= maxReplicationIDs {
				return errors.New("owner join budget exceeded")
			}
			extra = append(extra, ino)
		}
	}
	if _, e := in.ReadByte(); e != io.EOF || [32]byte(h.Sum(nil)) != s.Digest {
		return errors.New("invalid owner digest or trailing data")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(extra) > 0 {
		p.ids = append(p.ids, extra...)
		p.compact()
	}
	return nil
}
