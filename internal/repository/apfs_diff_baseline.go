package repository

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/restic/restic/internal/repository/crypto"
)

const maxAPFSDiffBaselineSize = 16 * 1024
const maxDataBaselineSize = 4 << 20

func (r *Repository) LoadDataBaseline(path, selection string) []byte {
	if selection == "" {
		return nil
	}
	return r.loadLocalBaseline(path, "data-events-v1:"+selection, maxDataBaselineSize)
}
func (r *Repository) StoreDataBaseline(path, selection string, payload []byte) error {
	if selection == "" {
		return fmt.Errorf("missing Data baseline identity")
	}
	return r.storeLocalBaseline(path, "data-events-v1:"+selection, payload, maxDataBaselineSize)
}

// Baseline records authorize source reuse, not just caching. Authenticate
// the entire record and bind it to this repository and exact selection.
// Unauthenticated legacy JSON files are intentionally never loaded.
func (r *Repository) apfsDiffBaselineDomain(selection string) []byte {
	return []byte("restic-apfs-diff-baseline-v1:" + r.cfg.ID.String() + ":" + selection + ":")
}

func (r *Repository) LoadAPFSDiffBaseline(path, selection string) []byte {
	return r.loadLocalBaseline(path, selection, maxAPFSDiffBaselineSize)
}

func (r *Repository) loadLocalBaseline(path, selection string, limit int64) []byte {
	if r.key == nil || selection == "" {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() < crypto.Extension || st.Size() > limit {
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(raw) < crypto.Extension || int64(len(raw)) > limit {
		return nil
	}
	n := r.key.NonceSize()
	plain, err := r.key.Open(nil, raw[:n], raw[n:], nil)
	if err != nil {
		return nil
	}
	domain := r.apfsDiffBaselineDomain(selection)
	if !bytes.HasPrefix(plain, domain) {
		return nil
	}
	return plain[len(domain):]
}

func (r *Repository) StoreAPFSDiffBaseline(path, selection string, payload []byte) error {
	return r.storeLocalBaseline(path, selection, payload, maxAPFSDiffBaselineSize)
}

func (r *Repository) storeLocalBaseline(path, selection string, payload []byte, limit int) error {
	if r.key == nil || selection == "" {
		return fmt.Errorf("missing APFS baseline identity")
	}
	plain := append(r.apfsDiffBaselineDomain(selection), payload...)
	if len(plain)+crypto.Extension > limit {
		return fmt.Errorf("APFS baseline too large")
	}
	nonce := crypto.NewRandomNonce()
	raw := r.key.Seal(append([]byte(nil), nonce...), nonce, plain, nil)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".apfs-baseline-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	n, err := f.Write(raw)
	if err != nil {
		return err
	}
	if n != len(raw) {
		return io.ErrShortWrite
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
