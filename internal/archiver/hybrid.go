package archiver

import (
	"errors"
	"fmt"

	"github.com/restic/restic/internal/apfs"
	"github.com/restic/restic/internal/fsevents"
)

// indexedDelta allows the lab to exercise the same reverse lookup, plan checks, archive and publication path without manufacturing replication receipts.
type indexedDelta interface {
	VisitIndexedIDs(func(uint64) error) error
	VisitIndexedNames(func(uint64, string) error) error
	CheckIndexedStream(uint64, uint64) error
}

// HybridChanges contains only positive invalidations. Events veto reuse directly, including ancestors, descendants of coarse events and alternate Data path spellings.
type HybridChanges struct {
	native        *apfs.NativeChanges
	writers       []uint64
	events        *fsevents.DirtyPathIndex
	root          string
	direct        bool
	boundaryFlags uint32
}

func NewHybridChanges(root string, native *apfs.NativeChanges, writers []uint64, replay *fsevents.IPCResponse) (*HybridChanges, error) {
	if native == nil || replay == nil || !replay.HistoryDone || replay.FullScanRequired || replay.CoverageFailure != "" || replay.VolumeUUID == "" || replay.CurrentEventID <= 1 || writers == nil || len(writers) > 1<<20 {
		return nil, errors.New("incomplete hybrid evidence")
	}
	for i, id := range writers {
		if id == 0 || i > 0 && id <= writers[i-1] {
			return nil, errors.New("invalid sampled ID set")
		}
	}
	events, direct, flags, err := fsevents.HybridHistory(root, replay)
	if err != nil {
		return nil, fmt.Errorf("hybrid event boundary flags=%#x: %w", flags, err)
	}
	return &HybridChanges{native: native, writers: append([]uint64(nil), writers...), events: events, root: root, direct: direct, boundaryFlags: flags}, nil
}

func (h *HybridChanges) VisitIndexedIDs(visit func(uint64) error) error {
	if err := h.native.VisitIDs(visit); err != nil {
		return err
	}
	for _, id := range h.writers {
		if !h.native.Contains(id) {
			if err := visit(id); err != nil {
				return err
			}
		}
	}
	return nil
}

// There is no replication catalog. Native directory IDs force relisting and the event index independently invalidates names at the point of reuse.
func (*HybridChanges) VisitIndexedNames(func(uint64, string) error) error { return nil }

func (*HybridChanges) CheckIndexedStream(ino, sid uint64) error {
	if ino == 0 || sid == 0 {
		return errors.New("invalid hybrid stream identity")
	}
	return nil
}

func (h *HybridChanges) Boundary() (bool, uint32) {
	return h.direct, h.boundaryFlags
}
