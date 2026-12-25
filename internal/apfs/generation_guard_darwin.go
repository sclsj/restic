package apfs

// A zero sample means the no-follow lookup failed or omitted an attribute.
type generationSample struct {
	device, inode uint64
	generation    uint32
}

// VetoParentReuse checks the two per-open samples against the independently
// statted file. Never carry a live observation across opens or aliases.
func (f *snapshotFile) VetoParentReuse(inode uint64) bool {
	return inode == 0 || f.archiveDeviceID == 0 || f.deviceID == 0 || f.archiveDeviceID == f.deviceID ||
		f.live.device != f.archiveDeviceID || f.frozen.device != f.deviceID ||
		f.live.inode != inode || f.frozen.inode != inode ||
		f.live.generation == 0 || f.live.generation != f.frozen.generation
}
