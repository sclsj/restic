//go:build !darwin

package apfs

import (
	"context"
	"errors"

	"github.com/restic/restic/internal/fs"
)

const DefaultDataVolume = "/System/Volumes/Data"

type SnapshotConfig struct {
	VolumePath      string
	MountBaseDir    string
	ExistingName    string
	KeepOnInterrupt bool
	MessageHandler  func(msg string, args ...any)
}

type SnapshotHandle struct {
	Name       string
	DateStamp  string
	VolumePath string
	MountPoint string
}

func CreateOrResumeSnapshot(_ context.Context, _ SnapshotConfig) (*SnapshotHandle, error) {
	return nil, errors.New("apfs snapshots are only supported on macOS (darwin)")
}

func (h *SnapshotHandle) MarkCompleted() {}
func (h *SnapshotHandle) Cleanup() error { return nil }
func (h *SnapshotHandle) ResolveSnapshotPath(logicalPath string) string {
	return logicalPath
}

type SnapshotFS struct {
	fs.FS
	Handle *SnapshotHandle
}

func NewSnapshotFS(base fs.FS, handle *SnapshotHandle) *SnapshotFS {
	return &SnapshotFS{FS: base, Handle: handle}
}
