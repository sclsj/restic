//go:build !darwin || !arm64 || !cgo

package apfs

import (
	"context"
	"errors"
)

func CompareReplication(context.Context, *SnapshotHandle, *SnapshotHandle) (*ReplicationChanges, error) {
	return nil, errors.New("APFS replication needs a tested macOS ARM64 build with cgo")
}
