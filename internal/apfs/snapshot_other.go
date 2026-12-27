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
	ExistingUUID    string // required when resuming a snapshot
	ExistingName    string
	BorrowExisting  bool // Comparison only. Leave a pre-existing mount with its owner.
	KeepOnInterrupt bool
	MessageHandler  func(msg string, args ...any)
}

type SnapshotHandle struct {
	UUID       string // persistent APFS snapshot identity
	Name       string
	DateStamp  string
	VolumePath string
	MountPoint string
}

func CreateOrResumeSnapshot(_ context.Context, _ SnapshotConfig) (*SnapshotHandle, error) {
	return nil, errors.New("apfs snapshots are only supported on macOS (darwin)")
}

func (h *SnapshotHandle) ValidateSource(context.Context) error {
	return errors.New("apfs snapshots are only supported on macOS")
}

func (h *SnapshotHandle) DeviceID() uint64 { return 0 }
func (h *SnapshotHandle) MarkCompleted()   {}
func (h *SnapshotHandle) Cleanup() error   { return nil }
func (h *SnapshotHandle) ResolveSnapshotPath(logicalPath string) string {
	return logicalPath
}

type SnapshotFS struct {
	CollectOwners bool
	fs.FS
	Handle *SnapshotHandle
}

func NewSnapshotFS(base fs.FS, handle *SnapshotHandle) *SnapshotFS {
	return &SnapshotFS{FS: base, Handle: handle}
}

type LocalSnapshotInfo struct {
	UUID string `json:"uuid,omitempty"`
	Name       string `json:"name"`
	DateStamp  string `json:"date_stamp"`
	VolumePath string `json:"volume_path"`
	MountPoint string `json:"mount_point,omitempty"`
	Mounted    bool   `json:"mounted"`
}

func ListLocalSnapshots(_ context.Context, _, _ string) ([]LocalSnapshotInfo, error) {
	return nil, errors.New("apfs snapshots are only supported on macOS (darwin)")
}

func CleanupOrphanedSnapshots(_ context.Context, _, _ string) ([]string, error) {
	return nil, errors.New("apfs snapshots are only supported on macOS (darwin)")
}
