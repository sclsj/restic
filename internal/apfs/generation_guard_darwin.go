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
	g := checkedGeneration(live, f.archiveDeviceID, inode)
	return g == 0 || g != checkedGeneration(f.frozenPath, f.deviceID, inode)
}
