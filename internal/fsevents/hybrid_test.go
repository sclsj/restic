package fsevents

import "testing"

func TestHybridBoundary(t *testing.T) {
	const root = "/private/tmp/selection"
	for _, p := range []string{"/tmp/SELECTION", "/System/Volumes/Data/private/tmp/selection", "/private/tmp"} {
		r := &IPCResponse{HistoryDone: true, Mode: string(ModeDiskHistory), DirtyPaths: []DirtyEntry{
			{Path: p, MustScanSubDirs: true, Flags: flagItemIsDirBit},
			{Path: root + "/written", MustScanSubDirs: true, Flags: flagMustScanBit},
		}}
		index, direct, flags, err := HybridHistory(root, r)
		if err != nil || !direct || flags != flagItemIsDirBit || !index.ShouldSkipDir(root+"/other") || index.ShouldSkipDir(root+"/written/nested") {
			t.Fatal(p, direct, flags, err)
		}
		for _, flag := range []uint32{flagMustScanBit, flagItemRenamedBit, 0x100, 0x200} {
			r.DirtyPaths[0].Flags |= flag
			if _, _, _, err := HybridHistory(root, r); err == nil {
				t.Fatal("accepted recursive boundary", p, flag)
			}
			r.DirtyPaths[0].Flags = flagItemIsDirBit
		}
	}
}
