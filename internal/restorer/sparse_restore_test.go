package restorer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/restic/restic/internal/apfs"
	"github.com/restic/restic/internal/data"
	"github.com/restic/restic/internal/restic"
)

func TestSparseFileRestoreRoundTripAndVerify(t *testing.T) {
	dst := t.TempDir()

	// Build a 16 MiB sparse VM layout with 3 allocated extents separated by large holes:
	//   [0 .. 128 KiB)           data (2 x 64 KiB blobs)
	//   [128 KiB .. 4 MiB)       sparse zero hole
	//   [4 MiB .. 4 MiB+192 KiB) data (64 KiB + 128 KiB blobs)
	//   [4 MiB+192 KiB .. 12 MiB) sparse zero hole
	//   [12 MiB .. 12 MiB+64 KiB) data (64 KiB blob)
	//   [12 MiB+64 KiB .. 16 MiB) trailing sparse zero hole
	const (
		kib       = 1024
		mib       = 1024 * 1024
		totalSize = 16 * mib
	)
	extents := []apfs.Extent{
		{LogicalOffset: 0, Length: 128 * kib, PhysicalOffset: 4096},
		{LogicalOffset: 128 * kib, Length: 4*mib - 128*kib, IsHole: true},
		{LogicalOffset: 4 * mib, Length: 192 * kib, PhysicalOffset: 819200},
		{LogicalOffset: 4*mib + 192*kib, Length: 8*mib - 192*kib, IsHole: true},
		{LogicalOffset: 12 * mib, Length: 64 * kib, PhysicalOffset: 1638400},
		{LogicalOffset: 12*mib + 64*kib, Length: 4*mib - 64*kib, IsHole: true},
	}

	makeChunk := func(size int, seed byte) []byte {
		b := make([]byte, size)
		for i := range b {
			b[i] = byte((i*17 + int(seed)) % 251 + 1)
		}
		return b
	}

	blobsData := [][]byte{
		makeChunk(64*kib, 1),
		makeChunk(64*kib, 2),
		makeChunk(64*kib, 3),
		makeChunk(128*kib, 4),
		makeChunk(64*kib, 5),
	}

	packID := restic.Hash([]byte("sparse-test-pack"))
	blobMap := make(map[restic.ID][]byte, len(blobsData))
	packBlobMap := make(map[restic.ID]restic.PackBlob, len(blobsData))
	var contentIDs restic.IDs
	for i, chunk := range blobsData {
		id := restic.Hash(chunk)
		blobMap[id] = chunk
		packBlobMap[id] = &testPackBlob{
			packID:     packID,
			handle:     restic.BlobHandle{Type: restic.DataBlob, ID: id},
			offset:     uint(i * 256 * kib),
			ciphertext: uint(len(chunk)),
			plaintext:  uint(len(chunk)),
		}
		contentIDs = append(contentIDs, id)
	}

	// Build expected reference image in memory to compare SHA-256 byte-for-byte.
	expected := make([]byte, totalSize)
	copy(expected[0:], blobsData[0])
	copy(expected[64*kib:], blobsData[1])
	copy(expected[4*mib:], blobsData[2])
	copy(expected[4*mib+64*kib:], blobsData[3])
	copy(expected[12*mib:], blobsData[4])
	expectedHash := sha256.Sum256(expected)

	idxFn := func(h restic.BlobHandle) []restic.PackBlob {
		if pb, ok := packBlobMap[h.ID]; ok {
			return []restic.PackBlob{pb}
		}
		return nil
	}
	loaderFn := func(_ context.Context, _ restic.ID, handles []restic.BlobHandle, handleBlobFn func(restic.BlobHandle, []byte, error) error) error {
		for _, h := range handles {
			if err := handleBlobFn(h, blobMap[h.ID], nil); err != nil {
				return err
			}
		}
		return nil
	}

	// Verify 1: Fresh sparse file restore + 100% all-holes sparse file restore.
	fr := newFileRestorer(dst, loaderFn, idxFn, 2, false, false, nil, nil, restic.ID{})
	fr.addFileWithExtents("vm-disk.img", contentIDs, totalSize, nil, extents)
	fr.addFileWithExtents("all-holes.img", nil, 8*mib, nil, []apfs.Extent{
		{LogicalOffset: 0, Length: 8 * mib, IsHole: true},
	})

	if err := fr.restoreFiles(context.Background()); err != nil {
		t.Fatalf("restoreFiles failed: %v", err)
	}

	restoredPath := filepath.Join(dst, "vm-disk.img")
	gotBytes, err := os.ReadFile(restoredPath)
	if err != nil {
		t.Fatalf("ReadFile restored sparse image: %v", err)
	}
	if len(gotBytes) != totalSize {
		t.Fatalf("restored size mismatch: got %d, want %d", len(gotBytes), totalSize)
	}
	if gotHash := sha256.Sum256(gotBytes); gotHash != expectedHash {
		t.Fatalf("restored sparse image SHA-256 mismatch: got %x, want %x", gotHash, expectedHash)
	}

	allHolesBytes, err := os.ReadFile(filepath.Join(dst, "all-holes.img"))
	if err != nil {
		t.Fatalf("ReadFile all-holes.img: %v", err)
	}
	if len(allHolesBytes) != 8*mib {
		t.Fatalf("all-holes size mismatch: got %d, want %d", len(allHolesBytes), 8*mib)
	}
	if !bytes.Equal(allHolesBytes, make([]byte, 8*mib)) {
		t.Fatal("all-holes.img contains non-zero bytes")
	}

	// Verify 2: verifySparseHolesZero passes on clean restored file and catches bit-rot inside a hole.
	f, err := os.OpenFile(restoredPath, os.O_RDWR, 0600)
	if err != nil {
		t.Fatalf("open restored file: %v", err)
	}
	if err := verifySparseHolesZero(f, extents, restoredPath, true); err != nil {
		_ = f.Close()
		t.Fatalf("verifySparseHolesZero failed on clean sparse file: %v", err)
	}
	// Inject a single non-zero byte inside the 4 MiB..12 MiB sparse hole.
	if _, err := f.WriteAt([]byte{0x42}, 8*mib); err != nil {
		_ = f.Close()
		t.Fatalf("WriteAt corrupt hole: %v", err)
	}
	if err := verifySparseHolesZero(f, extents, restoredPath, true); err == nil {
		_ = f.Close()
		t.Fatal("expected verifySparseHolesZero to detect non-zero byte inside sparse hole")
	}
	_ = f.Close()

	// Verify 3: Overwriting a dirty existing file clears stale bytes in hole regions.
	frOverwrite := newFileRestorer(dst, loaderFn, idxFn, 2, false, false, nil, nil, restic.ID{})
	existingState := &fileState{blobMatches: make([]bool, len(contentIDs)), sizeMatches: true}
	frOverwrite.addFileWithExtents("vm-disk.img", contentIDs, totalSize, existingState, extents)
	if err := frOverwrite.restoreFiles(context.Background()); err != nil {
		t.Fatalf("overwrite sparse restoreFiles failed: %v", err)
	}
	gotAfterOverwrite, err := os.ReadFile(restoredPath)
	if err != nil {
		t.Fatalf("ReadFile after overwrite: %v", err)
	}
	if gotHash := sha256.Sum256(gotAfterOverwrite); gotHash != expectedHash {
		t.Fatalf("overwrite sparse restore left stale hole bytes: got %x, want %x", gotHash, expectedHash)
	}

	// Verify 4: JSON round-trip through data.Node GenericAttributes[TypeDarwinSparseExtents].
	rawExtents, err := json.Marshal(extents)
	if err != nil {
		t.Fatalf("marshal extents: %v", err)
	}
	node := &data.Node{
		Name: "vm-disk.img",
		Type: data.NodeTypeFile,
		Size: totalSize,
		GenericAttributes: map[data.GenericAttributeType]json.RawMessage{
			data.TypeDarwinSparseExtents: rawExtents,
		},
	}
	parsed, err := apfs.ParseSparseExtents(node.GenericAttributes[data.TypeDarwinSparseExtents])
	if err != nil || len(parsed) != len(extents) || !apfs.HasSparseHoles(parsed) {
		t.Fatalf("ParseSparseExtents round-trip failed: len=%d err=%v", len(parsed), err)
	}
}

// Reproduces P1 bug: "Restore verification can accept corruption inside a sparse hole"
// Writing 5 nonzero bytes 1/4 of the way into a 32 MiB sparse file (inside a >16 MiB hole)
// MUST be caught by verifySparseHolesZero instead of skipped by 3-window sampling.
func TestSparseHoleVerificationDetectsCorruptionInside32MiBHole(t *testing.T) {
	const (
		kib       = 1024
		mib       = 1024 * 1024
		totalSize = 32 * mib
	)
	extents := []apfs.Extent{
		{LogicalOffset: 0, Length: 16 * kib, PhysicalOffset: 4096},
		{LogicalOffset: 16 * kib, Length: totalSize - 32*kib, IsHole: true},
		{LogicalOffset: totalSize - 16*kib, Length: 16 * kib, PhysicalOffset: 8192},
	}

	p := filepath.Join(t.TempDir(), "vm-32m.img")
	f, err := os.OpenFile(p, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0600)
	if err != nil {
		t.Fatalf("create sparse file: %v", err)
	}
	defer f.Close()
	if _, err := f.WriteAt(bytes.Repeat([]byte("A"), 16*kib), 0); err != nil {
		t.Fatalf("write head: %v", err)
	}
	if _, err := f.WriteAt(bytes.Repeat([]byte("Z"), 16*kib), int64(totalSize-16*kib)); err != nil {
		t.Fatalf("write tail: %v", err)
	}
	if err := f.Truncate(totalSize); err != nil {
		t.Fatalf("truncate: %v", err)
	}

	if err := verifySparseHolesZero(f, extents, p, true); err != nil {
		t.Fatalf("clean 32 MiB sparse file failed verification: %v", err)
	}

	// Corrupt 5 bytes at 1/4 of the file (8 MiB — outside start/middle/end 64 KiB windows!).
	quarterOffset := int64(totalSize / 4)
	if _, err := f.WriteAt([]byte("CORR!"), quarterOffset); err != nil {
		t.Fatalf("inject corruption: %v", err)
	}
	if err := verifySparseHolesZero(f, extents, p, true); err == nil {
		t.Fatalf("verifySparseHolesZero missed 5-byte corruption at offset %d inside >16 MiB hole", quarterOffset)
	}
}
