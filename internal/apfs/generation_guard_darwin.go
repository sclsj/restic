package apfs

import "strings"

// VetoParentReuse detects active writable mappings and changes after capture. Only the immutable snapshot supplies file contents.
func (f *snapshotFile) VetoParentReuse(live string, inode uint64) bool {
	if inode == 0 || f.archiveDeviceID == 0 || f.deviceID == 0 || f.archiveDeviceID == f.deviceID {
		return true
	}
	// Avoid following symlinks when probing the live name, including the standard macOS aliases.
	if strings.HasPrefix(live, "/tmp/") || strings.HasPrefix(live, "/var/") || strings.HasPrefix(live, "/etc/") {
		live = "/private" + live
	}
	if f.benchMode == "frozen" {
		return checkedGeneration(f.frozenPath, f.deviceID, inode) == 0
	}
	if f.benchMode == "two-snapshots" {
		a := checkedGeneration(f.benchOld.ResolveSnapshotPath(live), f.benchOld.DeviceID(), inode)
		return a == 0 || a != checkedGeneration(f.frozenPath, f.deviceID, inode)
	}
	var g uint32
	if f.liveSample.device != 0 {
		if f.liveSample.device != f.archiveDeviceID || f.liveSample.inode != inode {
			return true
		}
		g = f.liveSample.generation
	} else {
		g = checkedGeneration(live, f.archiveDeviceID, inode)
	}
	if g == 0 {
		return true
	}
	if f.frozenSample.device != 0 {
		return f.frozenSample.device != f.deviceID || f.frozenSample.inode != inode || f.frozenSample.generation != g
	}
	return g != checkedGeneration(f.frozenPath, f.deviceID, inode)
}
