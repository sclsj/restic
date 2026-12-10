package parity

import (
	"bytes"
	"crypto/rand"
	"path/filepath"
	"testing"
)

func TestReedSolomonEncodeVerifyAndReconstruct(t *testing.T) {
	enc, err := NewEncoder(10, 3)
	if err != nil {
		t.Fatalf("NewEncoder failed: %v", err)
	}

	orig := make([]byte, 128*1024+777) // intentionally non-aligned size
	if _, err := rand.Read(orig); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}

	shards, err := enc.Split(orig)
	if err != nil {
		t.Fatalf("Split: %v", err)
	}
	if err := enc.Encode(shards); err != nil {
		t.Fatalf("Encode: %v", err)
	}
	ok, err := enc.Verify(shards)
	if err != nil || !ok {
		t.Fatalf("Verify expected true, got (%v, %v)", ok, err)
	}

	// Corrupt 3 shards (2 data + 1 parity) simultaneously and reconstruct.
	shards[1] = nil
	shards[7] = make([]byte, len(shards[0]))
	shards[11] = nil
	valid := make([]bool, enc.TotalShards)
	for i := range valid {
		valid[i] = true
	}
	valid[1] = false
	valid[7] = false
	valid[11] = false

	if err := enc.Reconstruct(shards, valid); err != nil {
		t.Fatalf("Reconstruct failed: %v", err)
	}
	ok, err = enc.Verify(shards)
	if err != nil || !ok {
		t.Fatalf("post-reconstruct Verify failed: (%v, %v)", ok, err)
	}

	joined, err := enc.Join(shards, len(orig))
	if err != nil {
		t.Fatalf("Join failed: %v", err)
	}
	if !bytes.Equal(joined, orig) {
		t.Fatal("reconstructed payload does not match original bytes")
	}
}

func TestPackSidecarBitRotAndTruncationRepair(t *testing.T) {
	orig := make([]byte, 256*1024+13)
	if _, err := rand.Read(orig); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}

	sc, err := GeneratePackSidecar("pack-abc123", orig, 10, 2)
	if err != nil {
		t.Fatalf("GeneratePackSidecar: %v", err)
	}

	// Clean pack should verify with 0 corrupted shards.
	repaired, bad, err := VerifyAndRepairPack(orig, sc)
	if err != nil || len(bad) != 0 || !bytes.Equal(repaired, orig) {
		t.Fatalf("clean pack verify failed: bad=%v err=%v", bad, err)
	}

	// Flip bytes inside 2 distinct data shards (simulating silent cloud bit-rot).
	damaged := append([]byte(nil), orig...)
	damaged[100] ^= 0xFF
	damaged[sc.ShardSize*4+200] ^= 0x5A

	repaired, bad, err = VerifyAndRepairPack(damaged, sc)
	if err != nil {
		t.Fatalf("VerifyAndRepairPack should repair 2 bad shards, got error: %v", err)
	}
	if len(bad) != 2 || bad[0] != 0 || bad[1] != 4 {
		t.Fatalf("expected bad shards [0 4], got %v", bad)
	}
	if !bytes.Equal(repaired, orig) {
		t.Fatal("repaired pack bytes differ from original")
	}

	// Simulate truncated download losing the final 2 data shards.
	truncated := orig[:len(orig)-sc.ShardSize*2+10]
	repaired, bad, err = VerifyAndRepairPack(truncated, sc)
	if err != nil {
		t.Fatalf("VerifyAndRepairPack should recover 2 truncated shards, got error: %v", err)
	}
	if len(bad) != 2 {
		t.Fatalf("expected 2 corrupted tail shards, got %v", bad)
	}
	if !bytes.Equal(repaired, orig) {
		t.Fatal("repaired truncated pack differs from original")
	}

	// Corrupt 3 data shards (> ParityShards=2) -> must fail deterministically.
	unrecoverable := append([]byte(nil), orig...)
	unrecoverable[10] ^= 0xAA
	unrecoverable[sc.ShardSize*2+10] ^= 0xBB
	unrecoverable[sc.ShardSize*6+10] ^= 0xCC
	if _, _, err := VerifyAndRepairPack(unrecoverable, sc); err == nil {
		t.Fatal("expected unrecoverable error when 3 shards corrupted with 2 parity shards")
	}
}

func TestPackSidecarDiskRoundTripAndCRC32C(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "pack.fec.json")

	orig := []byte("restic macOS 12 APFS forward error correction test payload")
	sc, err := GeneratePackSidecar("test-pack", orig, 4, 2)
	if err != nil {
		t.Fatalf("GeneratePackSidecar: %v", err)
	}
	if err := WriteSidecarFile(path, sc); err != nil {
		t.Fatalf("WriteSidecarFile: %v", err)
	}

	loaded, err := ReadSidecarFile(path)
	if err != nil {
		t.Fatalf("ReadSidecarFile: %v", err)
	}
	if loaded.PackSHA256 != sc.PackSHA256 || loaded.HeaderCRC32C != sc.HeaderCRC32C {
		t.Fatalf("loaded sidecar mismatch: got %+v", loaded)
	}

	// Tamper with sidecar CRC32C and ensure integrity check catches it.
	loaded.HeaderCRC32C ^= 1
	if err := loaded.VerifySidecarIntegrity(); err == nil {
		t.Fatal("expected CRC32C integrity failure after tampering")
	}
}
