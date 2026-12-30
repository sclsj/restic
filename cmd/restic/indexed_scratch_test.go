//go:build darwin || linux

package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"

	bolt "go.etcd.io/bbolt"
)

func TestIndexedScratchIsAnonymous(t *testing.T) {
	path := t.TempDir()
	dir, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	tmp, err := newIndexedScratch(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer tmp.close()
	if names, err := os.ReadDir(path); err != nil || len(names) != 0 {
		t.Fatal("working file still reachable", names, err)
	}
	// A new file at the old name must not receive the mapping.
	replacement := filepath.Join(path, "work.db")
	if err := os.WriteFile(replacement, []byte("replacement"), 0600); err != nil {
		t.Fatal(err)
	}
	db, err := tmp.openDB()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	value := []byte("synthetic-private-name")
	err = db.Update(func(tx *bolt.Tx) error {
		b, err := tx.CreateBucket([]byte("test"))
		if err != nil {
			return err
		}
		return b.Put([]byte("k"), value)
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(tmp.reader)
	if err != nil || !bytes.Contains(raw, value) {
		t.Fatal("wrong sealing input", err)
	}
	if raw, err := os.ReadFile(replacement); err != nil || string(raw) != "replacement" {
		t.Fatal("reopened scratch by pathname", err)
	}
	if _, err := newIndexedScratch(dir); err == nil {
		t.Fatal("reused existing file")
	}
}

func TestIndexedReplacedDirectory(t *testing.T) {
	parent := t.TempDir()
	path := filepath.Join(parent, "state")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	dir, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	s := &indexedCLI{dir: dir}
	if err := s.checkDirectory(); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path, path+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := s.clearScratch(); err == nil {
		t.Fatal("accepted a different directory than the locked one")
	}
}
