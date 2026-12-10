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

func TestReedSolomonExhaustiveAllErasureCombinations(t *testing.T) {
	// For RS(6,2) = 8 total shards, exhaustively test EVERY C(8,2)=28 2-shard erasure pairs
	// (data+data, data+parity, parity+parity) to verify Cauchy matrix invertibility across all subsets.
	enc, err := NewEncoder(6, 2)
	if err != nil {
		t.Fatalf("NewEncoder(6,2): %v", err)
	}
	orig := make([]byte, 32*1024+19)
	if _, err := rand.Read(orig); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}
	baseShards, err := enc.Split(orig)
	if err != nil {
		t.Fatalf("Split: %v", err)
	}
	if err := enc.Encode(baseShards); err != nil {
		t.Fatalf("Encode: %v", err)
	}

	combos := 0
	for a := 0; a < enc.TotalShards; a++ {
		for b := a + 1; b < enc.TotalShards; b++ {
			combos++
			shards := make([][]byte, enc.TotalShards)
			valid := make([]bool, enc.TotalShards)
			for i := range shards {
				if i == a || i == b {
					shards[i] = nil
					valid[i] = false
				} else {
					shards[i] = append([]byte(nil), baseShards[i]...)
					valid[i] = true
				}
			}
			if err := enc.Reconstruct(shards, valid); err != nil {
				t.Fatalf("Reconstruct failed for erased pair (%d,%d): %v", a, b, err)
			}
			joined, err := enc.Join(shards, len(orig))
			if err != nil {
				t.Fatalf("Join failed for erased pair (%d,%d): %v", a, b, err)
			}
			if !bytes.Equal(joined, orig) {
				t.Fatalf("payload mismatch for erased pair (%d,%d)", a, b)
			}
		}
	}
	if combos != 28 {
		t.Fatalf("expected 28 combinations, tested %d", combos)
	}
}

func TestReedSolomonBoundaryPayloadSizes(t *testing.T) {
	sizes := []int{1, 7, 16, 1009, 65537}
	for _, sz := range sizes {
		orig := make([]byte, sz)
		if _, err := rand.Read(orig); err != nil {
			t.Fatalf("rand.Read(%d): %v", sz, err)
		}
		sc, err := GeneratePackSidecar("boundary-pack", orig, 4, 2)
		if err != nil {
			t.Fatalf("GeneratePackSidecar(size=%d): %v", sz, err)
		}

		// Flip first and last byte simultaneously.
		damaged := append([]byte(nil), orig...)
		damaged[0] ^= 0x01
		damaged[len(damaged)-1] ^= 0x80

		repaired, bad, err := VerifyAndRepairPack(damaged, sc)
		if err != nil {
			t.Fatalf("VerifyAndRepairPack(size=%d) failed: %v", sz, err)
		}
		if len(bad) == 0 {
			t.Fatalf("size=%d: expected >=1 bad shard reported", sz)
		}
		if !bytes.Equal(repaired, orig) {
			t.Fatalf("size=%d: repaired bytes mismatch", sz)
		}

		// Corrupt one parity shard in the sidecar itself + one data shard in the pack:
		// First verify CRC32C rejects unauthenticated tampering; then with header CRC
		// recomputed, verify SHA-256 shard detection still recovers using the remaining parity shard.
		if sz >= 16 {
			scCopy := *sc
			scCopy.ParityData = append([][]byte(nil), sc.ParityData...)
			corruptParity := append([]byte(nil), sc.ParityData[0]...)
			corruptParity[0] ^= 0xFF
			scCopy.ParityData[0] = corruptParity

			if err := scCopy.VerifySidecarIntegrity(); err == nil {
				t.Fatalf("size=%d: expected CRC32C integrity failure when ParityData is tampered", sz)
			}

			scCopy.HeaderCRC32C = scCopy.computeHeaderCRC32C()
			oneBad := append([]byte(nil), orig...)
			oneBad[0] ^= 0x40
			repaired2, _, err := VerifyAndRepairPack(oneBad, &scCopy)
			if err != nil {
				t.Fatalf("size=%d: expected recovery with 1 bad data + 1 bad parity shard, got err: %v", sz, err)
			}
			if !bytes.Equal(repaired2, orig) {
				t.Fatalf("size=%d: repaired bytes mismatch with corrupted parity shard", sz)
			}
		}
	}
}

