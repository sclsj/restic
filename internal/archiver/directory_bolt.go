//go:build (darwin || linux) && (amd64 || arm64)

package archiver

import (
	"bytes"
	"errors"
	"os"
	"syscall"
	"time"

	bolt "go.etcd.io/bbolt"
)

var directoryBucket = []byte("checkpoints-v1")

type boltCheckpoints struct{ *bolt.DB }

func init() {
	openCheckpointDB = func(path string, existing bool) (checkpointDB, error) {
		// A required resume must never create or initialize a missing sidecar.
		opts := &bolt.Options{Timeout: time.Second}
		opts.OpenFile = func(name string, flags int, mode os.FileMode) (*os.File, error) {
			flags |= syscall.O_NOFOLLOW
			if existing {
				flags &^= os.O_CREATE
			} else {
				flags |= os.O_CREATE | os.O_EXCL
			}
			f, err := os.OpenFile(name, flags, mode)
			if err != nil {
				return nil, err
			}
			info, err := f.Stat()
			if err != nil || !info.Mode().IsRegular() || (existing && info.Size() == 0) || info.Sys().(*syscall.Stat_t).Nlink != 1 {
				_ = f.Close()
				return nil, errors.New("unsafe directory checkpoint file")
			}
			return f, nil
		}
		db, err := bolt.Open(path, 0600, opts)
		if err != nil {
			return nil, err
		}
		if !existing {
			if err = db.Update(func(t *bolt.Tx) error { _, err := t.CreateBucket(directoryBucket); return err }); err != nil {
				_ = db.Close()
				return nil, err
			}
		}
		return boltCheckpoints{db}, nil
	}
}
func (db boltCheckpoints) close() error { return db.Close() }
func (db boltCheckpoints) get(key [32]byte) (v []byte, err error) {
	err = db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket(directoryBucket)
		if b == nil {
			return errors.New("missing directory checkpoint bucket")
		}
		v = bytes.Clone(b.Get(key[:]))
		return nil
	})
	return
}
func (db boltCheckpoints) update(batch map[[32]byte][]byte) error {
	return db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(directoryBucket)
		if b == nil {
			return errors.New("missing directory checkpoint bucket")
		}
		for k, v := range batch {
			var err error
			if v == nil {
				err = b.Delete(k[:])
			} else {
				err = b.Put(k[:], v)
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
}
