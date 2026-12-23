//go:build !darwin || !arm64 || !cgo

package apfs

import (
	"context"
	"errors"
)

func NativeSupported() error {
	return errors.New("native APFS diff requires a supported macOS arm64 build with cgo")
}
func CompareNative(context.Context, *SnapshotHandle, *SnapshotHandle) (*NativeChanges, error) {
	return nil, NativeSupported()
}
