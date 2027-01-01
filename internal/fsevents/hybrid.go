package fsevents

import (
	"errors"
	"strings"
)

// Darwin's kFSEventStreamEventFlagItemInodeMetaMod. This is kept portable for planner tests.
const flagInodeMetaModBit uint32 = 0x00000400

// HybridHistory adapts device replay for the native-ID and writer-assisted planner only. Ordinary disk history sets MustScanSubDirs on every entry. At the selection boundary we distinguish a pure directory metadata notification from a kernel demand to descend. Relist the root and reread immediate files for that one case. Retain all descendant events. Refuse other boundary events, including compaction and dropped-history flags.
func HybridHistory(root string, replay *IPCResponse) (index *DirtyPathIndex, direct bool, boundaryFlags uint32, err error) {
	if replay == nil || !replay.HistoryDone || replay.FullScanRequired || replay.CoverageFailure != "" {
		return nil, false, 0, errors.New("incomplete hybrid history")
	}
	key := func(p string) string {
		folded := dirtyPathKey(normalizeSnapPath(p))
		if strings.HasPrefix(folded, dataVolumeChildPrefix) {
			return folded[len(dataVolumeKey):]
		}
		return folded
	}
	selected := key(root)
	if !strings.HasPrefix(root, "/") || selected == "/" || selected == dataVolumeKey {
		return nil, false, 0, errors.New("invalid hybrid selection")
	}
	index = newDirtyPathIndex(len(replay.DirtyPaths))
	for _, entry := range replay.DirtyPaths {
		event := key(entry.Path)
		if !strings.HasPrefix(entry.Path, "/") || event == "/" || event == dataVolumeKey {
			return nil, false, entry.Flags, errors.New("unbounded hybrid event")
		}
		if event == selected || strings.HasPrefix(selected, event+"/") {
			boundaryFlags |= entry.Flags
			if replay.Mode != string(ModeDiskHistory) || entry.Flags != flagItemIsDirBit|flagInodeMetaModBit {
				return nil, false, boundaryFlags, errors.New("recursive event covers the whole hybrid selection")
			}
			direct = true
			continue
		}
		index.addEntry(entry)
	}
	return index, direct, boundaryFlags, nil
}
