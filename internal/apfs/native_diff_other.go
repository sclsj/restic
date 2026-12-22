//go:build !darwin || !arm64 || !cgo

package apfs

import (
	"context"
	"errors"
)

func NativeSupported() error {
	return errors.New("native APFS diff requires a supported macOS arm64 build with cgo")
}
func NativeXID(context.Context, *SnapshotHandle) (uint64, error) { return 0, NativeSupported() }
func CompareNative(context.Context, *SnapshotHandle, *SnapshotHandle, uint64, uint64, bool) (*NativePlan, error) {
	return nil, NativeSupported()
}
func InspectNative(context.Context, string, string) (NativeDiffStats, error) {
	return NativeDiffStats{}, NativeSupported()
}
