//go:build darwin || linux

package archiver

import (
	"fmt"
	"os"
	"syscall"
)

// Never pass a historical journal to openResumeJournal. In particular, an
// incompatible journal must not be replaced, locked for append or repaired.
func openLegacyFile(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		_ = f.Close()
		return nil, fmt.Errorf("expected a regular journal file")
	}
	return f, nil
}
