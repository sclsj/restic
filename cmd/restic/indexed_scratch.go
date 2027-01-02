package main

import (
	"errors"
	"os"
	"path/filepath"
	"time"

	bolt "go.etcd.io/bbolt"
)

// Keep two descriptors for the same private file. bbolt takes the writable
// descriptor. The second stays open for sealing after the database closes.
// No mapping bytes are written until the empty file is durably unlinked.
type indexedScratch struct {
	writer, reader *os.File
}

func newIndexedScratch(dir *os.File) (*indexedScratch, error) {
	name := filepath.Join(dir.Name(), "work.db")
	w, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	r, err := os.Open(name)
	if err != nil {
		_ = w.Close()
		return nil, err
	}
	tmp := &indexedScratch{writer: w, reader: r}
	a, errA := w.Stat()
	b, errB := r.Stat()
	if errA != nil || errB != nil || !os.SameFile(a, b) || !a.Mode().IsRegular() || a.Size() != 0 {
		tmp.close()
		return nil, errors.New("unverified indexed scratch file")
	}
	if err := os.Remove(name); err != nil {
		tmp.close()
		return nil, err
	}
	if err := dir.Sync(); err != nil {
		tmp.close()
		return nil, err
	}
	return tmp, nil
}

func (s *indexedScratch) openDB() (*bolt.DB, error) {
	if s == nil || s.writer == nil {
		return nil, errors.New("missing indexed scratch descriptor")
	}
	if _, err := s.writer.Seek(0, 0); err != nil {
		return nil, err
	}
	return bolt.Open(s.writer.Name(), 0600, &bolt.Options{
		Timeout: time.Second,
		OpenFile: func(string, int, os.FileMode) (*os.File, error) {
			f := s.writer
			if f == nil {
				return nil, errors.New("indexed scratch reopened")
			}
			s.writer = nil
			return f, nil
		},
	})
}

func (s *indexedScratch) close() {
	if s == nil {
		return
	}
	if s.writer != nil {
		_ = s.writer.Close()
		s.writer = nil
	}
	if s.reader != nil {
		_ = s.reader.Close()
		s.reader = nil
	}
}
