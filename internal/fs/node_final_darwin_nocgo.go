//go:build darwin && !cgo

package fs

import (
	"fmt"

	"github.com/restic/restic/internal/data"
)

func nodeRestoreFinalAttributes(node *data.Node, path string) error {
	if _, ok := node.GenericAttributes[data.TypeDarwinFileMetadata]; ok {
		return fmt.Errorf("cannot restore Darwin metadata for %q without cgo", path)
	}
	return nil
}
