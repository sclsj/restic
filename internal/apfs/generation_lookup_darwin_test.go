//go:build darwin && cgo

package apfs

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestGenerationLookupMatchesStat(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var volume syscall.Statfs_t
	if err := syscall.Statfs(root, &volume); err != nil {
		t.Fatal(err)
	}
	if statfsString(volume.Fstypename[:]) != "apfs" {
		t.Skip("requires APFS")
	}
	name := filepath.Join(root, "inode")
	if err := os.WriteFile(name, []byte("immutable"), 0600); err != nil {
		t.Fatal(err)
	}
	var st syscall.Stat_t
	if err := syscall.Lstat(name, &st); err != nil {
		t.Fatal(err)
	}
	got := sampleGeneration(name)
	if got.device != uint64(st.Dev) || got.inode != st.Ino || got.generation == 0 {
		t.Fatalf("unusable identity %+v", got)
	}
	if err := os.Remove(name); err != nil {
		t.Fatal(err)
	}
	if got := sampleGeneration(name); got != (generationSample{}) {
		t.Fatal("retained deleted file")
	}
}
