//go:build darwin && !cgo

package apfs

func snapshotGenerationProbe(*SnapshotFS,string)(uint32,uint64){return 0,0}
