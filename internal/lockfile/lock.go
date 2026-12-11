// Package lockfile provides process-owned local sidecar locks. Never unlink a
// lock file: another process may already hold its inode. The OS releases the
// advisory lock when its owner exits, including on SIGKILL.
package lockfile

import (
	"fmt"
	"os"
	"path/filepath"
)

// Acquire obtains an exclusive, non-blocking lock for a stable path.
func Acquire(path string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	dir, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	f, err := acquire(filepath.Join(dir, filepath.Base(path)))
	if err != nil {
		return nil, fmt.Errorf("cannot acquire local state lock %q: %w", path, err)
	}
	return f, nil
}
