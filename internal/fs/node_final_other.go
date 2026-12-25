//go:build !darwin

package fs

import "github.com/restic/restic/internal/data"

func nodeRestoreFinalAttributes(_ *data.Node, _ string) error { return nil }
