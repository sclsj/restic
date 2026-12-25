//go:build !darwin || !cgo

package fs

import "github.com/restic/restic/internal/data"

func nodeRestoreFinalAttributes(_ *data.Node, _ string) error { return nil }
