//go:build !darwin && !linux

package archiver

import (
	"fmt"
	"os"
)

func openLegacyFile(string) (*os.File, error) {
	return nil, fmt.Errorf("legacy APFS journals are unsupported on this platform")
}
