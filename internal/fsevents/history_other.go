//go:build !darwin || !cgo

package fsevents

import (
	"context"
	"errors"
	"time"
)

var errFSEventsUnsupported = errors.New("fsevents disk history replay is only supported on macOS (darwin with cgo)")

func GetCurrentEventID() uint64 {
	return 0
}

func GetVolumeUUID(_ string) (string, error) {
	return "", errFSEventsUnsupported
}

func LookupEventIDBeforeTime(_ string, _ time.Time) (uint64, error) {
	return 0, errFSEventsUnsupported
}

func ReplayFromDisk(_ context.Context, _ []string, _ uint64, _ string) (*IPCResponse, error) {
	return nil, errFSEventsUnsupported
}

func DataEventID() uint64 { return 0 }
func ReplayDataVolume(_ context.Context, _ []string, _ uint64, _ string) (*IPCResponse, error) {
	return nil, errFSEventsUnsupported
}

func dataEventIDAt(time.Time) uint64 { return 0 }
