package fsevents

import (
	"errors"
	"strings"
)

// HybridHistory adapts a device replay for the native-ID and writer-assisted planner only. Ordinary history mode recursively expands every entry. A directory notification at the selection boundary with no kernel request to descend can instead relist the root and reread its immediate files. The other two signals and the retained history entries cover deeper edits. This is a heuristic, not a certificate of clean descendants.
func HybridHistory(root string, replay *IPCResponse) (index *DirtyPathIndex, direct bool, boundaryFlags uint32, err error) {
	if replay == nil || !replay.HistoryDone || replay.FullScanRequired || replay.CoverageFailure != "" {
		return nil, false, 0, errors.New("incomplete hybrid history")
	}
	key := func(p string) string {
		return strings.TrimPrefix(dirtyPathKey(normalizeSnapPath(p)), dataVolumeKey+"/")
	}
	selected := strings.TrimPrefix(key(root), "/")
	if selected == "" || !strings.HasPrefix(root, "/") {
		return nil, false, 0, errors.New("invalid hybrid selection")
	}
	index = newDirtyPathIndex(len(replay.DirtyPaths))
	for _, entry := range replay.DirtyPaths {
		event := strings.TrimPrefix(key(entry.Path), "/")
		if event == selected || strings.HasPrefix(selected, event+"/") || event == "" || dirtyPathKey(entry.Path) == dataVolumeKey {
			boundaryFlags |= entry.Flags
			if replay.Mode != string(ModeDiskHistory) || !strings.HasPrefix(entry.Path, "/") || event == "" || dirtyPathKey(entry.Path) == dataVolumeKey || entry.Flags&(flagMustScanBit|flagItemRenamedBit|0x100|0x200) != 0 {
				return nil, false, boundaryFlags, errors.New("recursive event covers the whole hybrid selection")
			}
			direct = true
			continue
		}
		index.addEntry(entry)
	}
	return index, direct, boundaryFlags, nil
}
