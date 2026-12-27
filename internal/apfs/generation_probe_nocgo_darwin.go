//go:build darwin && !cgo

package apfs

func snapshotGenerationProbe(*SnapshotFS, string) (uint32, uint64) { return 0, 0 }

func sampleGeneration(string) generationSample { return generationSample{} }

func sampleOwner(string)(generationSample,uint64){return generationSample{},0}
