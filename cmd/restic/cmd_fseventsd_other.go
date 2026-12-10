//go:build !darwin || !cgo

package main

import (
	"context"
	"fmt"
)

func runFSEventsDaemon(_ context.Context, _ FSEventsDaemonOptions) error {
	return fmt.Errorf("fseventsd requires macOS (darwin) with CGO_ENABLED=1")
}
