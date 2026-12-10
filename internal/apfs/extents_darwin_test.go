//go:build darwin

package apfs

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestQueryExtentsSparseAPFSFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "sparse-vm.img")

	f, err := os.Create(p)
	if err != nil {
		t.Fatalf("create sparse file: %v", err)
	}
	defer f.Close()

	// Create a 64 MiB sparse APFS file: truncate first, then write two 256 KiB extents
	// separated by a 32 MiB hole and followed by a ~31.75 MiB trailing hole.
	const totalSize = 64 * 1024 * 1024
	const secondOff = 32 * 1024 * 1024
	if err := f.Truncate(totalSize); err != nil {
		t.Fatalf("Truncate: %v", err)
	}

	payload := make([]byte, 256*1024)
	for i := range payload {
		payload[i] = byte(i%251 + 1)
	}
	if _, err := f.WriteAt(payload, 0); err != nil {
		t.Fatalf("WriteAt(0): %v", err)
	}
	if _, err := f.WriteAt(payload, secondOff); err != nil {
		t.Fatalf("WriteAt(32MiB): %v", err)
	}
	if err := f.Sync(); err != nil {
		t.Fatalf("Sync: %v", err)
	}

	em, err := QueryExtents(f)
	if err != nil {
		t.Fatalf("QueryExtents: %v", err)
	}
	t.Logf("APFS sparse file: LogicalSize=%d AllocatedBytes=%d HoleBytes=%d Extents=%d",
		em.LogicalSize, em.AllocatedBytes, em.HoleBytes, len(em.Extents))

	if em.LogicalSize != totalSize {
		t.Fatalf("expected LogicalSize=%d, got %d", totalSize, em.LogicalSize)
	}
	if em.HoleBytes < 48*1024*1024 {
		t.Fatalf("expected >=48 MiB sparse holes on APFS, got HoleBytes=%d AllocatedBytes=%d", em.HoleBytes, em.AllocatedBytes)
	}
	if em.AllocatedBytes < int64(2*len(payload)) {
		t.Fatalf("expected >=%d allocated bytes, got %d", 2*len(payload), em.AllocatedBytes)
	}
}

func TestQueryExtentsAPFSClonefilePhysicalOffset(t *testing.T) {
	dir := t.TempDir()
	srcPath := filepath.Join(dir, "orig.bin")
	clonePath := filepath.Join(dir, "clone.bin")

	data := make([]byte, 2*1024*1024)
	for i := range data {
		data[i] = byte((i * 31) % 251)
	}
	if err := os.WriteFile(srcPath, data, 0600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	// Create an APFS Copy-on-Write clone via `cp -c`.
	if out, err := exec.Command("/bin/cp", "-c", srcPath, clonePath).CombinedOutput(); err != nil {
		t.Skipf("cp -c (APFS clonefile) unavailable on temp volume: %v (%s)", err, string(out))
	}

	f1, err := os.Open(srcPath)
	if err != nil {
		t.Fatalf("open orig: %v", err)
	}
	defer f1.Close()

	f2, err := os.Open(clonePath)
	if err != nil {
		t.Fatalf("open clone: %v", err)
	}
	defer f2.Close()

	em1, err := QueryExtents(f1)
	if err != nil {
		t.Fatalf("QueryExtents(orig): %v", err)
	}
	em2, err := QueryExtents(f2)
	if err != nil {
		t.Fatalf("QueryExtents(clone): %v", err)
	}

	if len(em1.Extents) == 0 || len(em2.Extents) == 0 {
		t.Fatalf("expected non-empty extents: orig=%d clone=%d", len(em1.Extents), len(em2.Extents))
	}
	t.Logf("APFS clonefile F_LOG2PHYS_EXT: orig phys=%d len=%d | clone phys=%d len=%d",
		em1.Extents[0].PhysicalOffset, em1.Extents[0].Length,
		em2.Extents[0].PhysicalOffset, em2.Extents[0].Length)

	if em1.Extents[0].PhysicalOffset <= 0 || em1.Extents[0].PhysicalOffset != em2.Extents[0].PhysicalOffset {
		t.Fatalf("expected matching non-zero physical disk offset for APFS clone, got orig=%d clone=%d",
			em1.Extents[0].PhysicalOffset, em2.Extents[0].PhysicalOffset)
	}
}

func TestResolveSnapshotPathFirmlinks(t *testing.T) {
	h := &SnapshotHandle{
		VolumePath: DefaultDataVolume,
		MountPoint: "/var/run/restic-apfs/snap-2026-12-09-220000",
	}
	got := h.ResolveSnapshotPath("/Users/alice/vm.img")
	want := "/var/run/restic-apfs/snap-2026-12-09-220000/Users/alice/vm.img"
	if got != want {
		t.Fatalf("firmlink resolve: got %q, want %q", got, want)
	}

	gotData := h.ResolveSnapshotPath("/System/Volumes/Data/Users/alice/vm.img")
	if gotData != want {
		t.Fatalf("Data volume resolve: got %q, want %q", gotData, want)
	}

	gotVar := h.ResolveSnapshotPath("/var/folders/test/file.bin")
	wantVar := "/var/run/restic-apfs/snap-2026-12-09-220000/private/var/folders/test/file.bin"
	if gotVar != wantVar {
		t.Fatalf("/var symlink resolve: got %q, want %q", gotVar, wantVar)
	}
}

func TestAPFSClonefileMutateMiddleAndAppend(t *testing.T) {
	dir := t.TempDir()
	origPath := filepath.Join(dir, "base-2g-sim.bin")
	clonePath := filepath.Join(dir, "clone-mutated.bin")

	// Create an 8 MiB file, clone it via APFS CoW (`cp -c`), then overwrite 64 KiB
	// in the middle (offset 4 MiB) and append 256 KiB at the end.
	const (
		origSize   = 8 * 1024 * 1024
		mutateOff  = 4 * 1024 * 1024
		mutateSize = 64 * 1024
		appendSize = 256 * 1024
	)
	orig := make([]byte, origSize)
	for i := range orig {
		orig[i] = byte((i*13 + 7) % 251)
	}
	ofWrite, err := os.OpenFile(origPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		t.Fatalf("create orig: %v", err)
	}
	if _, err := ofWrite.Write(orig); err != nil {
		_ = ofWrite.Close()
		t.Fatalf("Write orig: %v", err)
	}
	if err := ofWrite.Sync(); err != nil {
		_ = ofWrite.Close()
		t.Fatalf("Sync orig: %v", err)
	}
	_ = ofWrite.Close()

	if out, err := exec.Command("/bin/cp", "-c", origPath, clonePath).CombinedOutput(); err != nil {
		t.Skipf("cp -c (APFS clonefile) unavailable: %v (%s)", err, string(out))
	}

	// Mutate 64 KiB in the middle + append 256 KiB to the clone.
	cf, err := os.OpenFile(clonePath, os.O_RDWR, 0600)
	if err != nil {
		t.Fatalf("OpenFile clone: %v", err)
	}
	patch := make([]byte, mutateSize)
	for i := range patch {
		patch[i] = 0xA5
	}
	if _, err := cf.WriteAt(patch, mutateOff); err != nil {
		_ = cf.Close()
		t.Fatalf("WriteAt middle mutation: %v", err)
	}
	tail := make([]byte, appendSize)
	for i := range tail {
		tail[i] = 0x5A
	}
	if _, err := cf.WriteAt(tail, origSize); err != nil {
		_ = cf.Close()
		t.Fatalf("WriteAt tail append: %v", err)
	}
	if err := cf.Sync(); err != nil {
		_ = cf.Close()
		t.Fatalf("Sync clone: %v", err)
	}

	of, err := os.Open(origPath)
	if err != nil {
		_ = cf.Close()
		t.Fatalf("Open orig: %v", err)
	}
	defer of.Close()
	defer cf.Close()

	emOrig, err := QueryExtents(of)
	if err != nil {
		t.Fatalf("QueryExtents(orig): %v", err)
	}
	emClone, err := QueryExtents(cf)
	if err != nil {
		t.Fatalf("QueryExtents(clone): %v", err)
	}

	if emClone.LogicalSize != origSize+appendSize {
		t.Fatalf("clone logical size = %d, want %d", emClone.LogicalSize, origSize+appendSize)
	}

	// Check how many physical byte ranges of the clone still map directly inside
	// the original file's physical disk extents (APFS Copy-on-Write block sharing).
	var sharedBytes, newBytes int64
	for _, ce := range emClone.Extents {
		if ce.IsHole || ce.PhysicalOffset <= 0 {
			continue
		}
		matched := false
		for _, oe := range emOrig.Extents {
			if oe.IsHole || oe.PhysicalOffset <= 0 {
				continue
			}
			// A cloned sub-extent after middle CoW split sits inside the original physical span.
			if ce.PhysicalOffset >= oe.PhysicalOffset && ce.PhysicalOffset+ce.Length <= oe.PhysicalOffset+oe.Length {
				matched = true
				break
			}
		}
		if matched {
			sharedBytes += ce.Length
		} else {
			newBytes += ce.Length
		}
	}

	t.Logf("APFS CoW clone mutate+append: origExtents=%d cloneExtents=%d sharedPhysBytes=%d newPhysBytes=%d",
		len(emOrig.Extents), len(emClone.Extents), sharedBytes, newBytes)

	// At minimum the untouched [0, mutateOff) 4 MiB prefix must remain physically shared
	// with the original file; APFS may coalesce the mutated middle + tail append into a
	// single CoW allocation on the second half.
	if sharedBytes < mutateOff {
		t.Fatalf("expected >=%d bytes of unmodified shared physical extents on APFS CoW clone, got %d", mutateOff, sharedBytes)
	}
	if newBytes < mutateSize+appendSize {
		t.Fatalf("expected >=%d bytes of newly allocated CoW/appended extents, got %d", mutateSize+appendSize, newBytes)
	}
}

