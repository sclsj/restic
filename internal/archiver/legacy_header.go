package archiver

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
)

// A v4 Data backup appends three headers before recording any files.
// The final cursor is host-wide. It cannot seed a device-relative stream.
func legacyPrefix(r *bufio.Reader) (ResumeHeader, int64, error) {
	var prev ResumeHeader
	var offset int64
	for i := 0; i < 3; i++ {
		line, err := r.ReadSlice('\n')
		if err != nil {
			return ResumeHeader{}, 0, fmt.Errorf("reading legacy header %d: %w", i+1, err)
		}
		offset += int64(len(line))
		var e journalEntry
		if json.Unmarshal(journalPayload(bytes.TrimRight(line, "\r\n")), &e) != nil || e.Kind != "header" || e.Header == nil {
			return ResumeHeader{}, 0, fmt.Errorf("invalid legacy header %d", i+1)
		}
		h := *e.Header
		if h.Version != 4 || h.DirectoryStore != "" || h.VolumePath != "/System/Volumes/Data" || h.RepoID == "" || h.Selection == "" || h.StartedAt.IsZero() ||
			(i == 0 && (h.APFSSnapshotName != "" || h.APFSSnapshotUUID != "")) ||
			(i > 0 && (h.APFSSnapshotName == "" || h.APFSSnapshotUUID == "" || h.RepoID != prev.RepoID || h.Selection != prev.Selection || !h.StartedAt.Equal(prev.StartedAt))) ||
			(i < 2 && (h.FSEventsCursor != 0 || h.FSEventsVolumeUUID != "")) ||
			(i == 2 && (h.APFSSnapshotName != prev.APFSSnapshotName || h.APFSSnapshotUUID != prev.APFSSnapshotUUID || h.FSEventsCursor == 0 || h.FSEventsVolumeUUID == "")) {
			return ResumeHeader{}, 0, fmt.Errorf("inconsistent or unsupported legacy header %d", i+1)
		}
		h.StartedAt = h.StartedAt.UTC()
		prev = h
	}
	return prev, offset, nil
}

func ReadLegacyHeader(path string) (ResumeHeader, error) {
	f, err := openLegacyFile(path)
	if err != nil {
		return ResumeHeader{}, err
	}
	defer f.Close()
	h, _, err := legacyPrefix(bufio.NewReaderSize(f, 64<<10))
	return h, err
}
