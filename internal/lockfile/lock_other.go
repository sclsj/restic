//go:build !darwin && !linux && !freebsd && !openbsd && !netbsd && !dragonfly && !windows

package lockfile

import (
	"fmt"
	"os"
)

func acquire(_ string) (*os.File, error) {
	return nil, fmt.Errorf("exclusive local state locks are unsupported on this platform")
}
