package parity

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"os"
)

const (
	// SidecarFormatVersion identifies authenticated Reed-Solomon pack parity sidecars.
	SidecarFormatVersion = "restic-fec-v1"
	// DefaultDataShards and DefaultParityShards provide 20% parity overhead (recovers up to 2 corrupted shards per pack).
	DefaultDataShards   = 10
	DefaultParityShards = 2
)

var crc32cTable = crc32.MakeTable(crc32.Castagnoli)

// PackParitySidecar stores cryptographic SHA-256 checksums for the full pack and each shard,
// Reed-Solomon parity shards for automatic error correction, and a CRC32C Castagnoli
// header integrity tag so silent cloud bit-rot or truncated downloads can be detected and repaired.
type PackParitySidecar struct {
	Version      string   `json:"version"`
	PackID       string   `json:"pack_id"`
	OriginalSize int      `json:"original_size"`
	DataShards   int      `json:"data_shards"`
	ParityShards int      `json:"parity_shards"`
	ShardSize    int      `json:"shard_size"`
	PackSHA256   string   `json:"pack_sha256"`
	ShardSHA256  []string `json:"shard_sha256"`
	ParityData   [][]byte `json:"parity_data"`
	HeaderCRC32C uint32   `json:"header_crc32c"`
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func (sc *PackParitySidecar) computeHeaderCRC32C() uint32 {
	h := crc32.New(crc32cTable)
	_, _ = h.Write([]byte(sc.Version))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(sc.PackID))
	_, _ = h.Write([]byte{0})
	var nums [16]byte
	binary.LittleEndian.PutUint32(nums[0:4], uint32(sc.OriginalSize))
	binary.LittleEndian.PutUint32(nums[4:8], uint32(sc.DataShards))
	binary.LittleEndian.PutUint32(nums[8:12], uint32(sc.ParityShards))
	binary.LittleEndian.PutUint32(nums[12:16], uint32(sc.ShardSize))
	_, _ = h.Write(nums[:])
	_, _ = h.Write([]byte(sc.PackSHA256))
	for _, s := range sc.ShardSHA256 {
		_, _ = h.Write([]byte(s))
	}
	for _, p := range sc.ParityData {
		_, _ = h.Write(p)
	}
	return h.Sum32()
}

// VerifySidecarIntegrity validates the sidecar's CRC32C checksum and structural invariants.
func (sc *PackParitySidecar) VerifySidecarIntegrity() error {
	if sc == nil {
		return errors.New("parity: nil sidecar")
	}
	if sc.Version != SidecarFormatVersion {
		return fmt.Errorf("parity: unsupported sidecar version %q", sc.Version)
	}
	expected := sc.computeHeaderCRC32C()
	if sc.HeaderCRC32C != expected {
		return fmt.Errorf("parity: sidecar CRC32C mismatch (got 0x%08x, want 0x%08x)", sc.HeaderCRC32C, expected)
	}
	if len(sc.ShardSHA256) != sc.DataShards+sc.ParityShards {
		return fmt.Errorf("parity: expected %d shard digests, got %d", sc.DataShards+sc.ParityShards, len(sc.ShardSHA256))
	}
	if len(sc.ParityData) != sc.ParityShards {
		return fmt.Errorf("parity: expected %d parity shards, got %d", sc.ParityShards, len(sc.ParityData))
	}
	return nil
}

// GeneratePackSidecar computes SHA-256 digests and Reed-Solomon parity shards for a pack.
func GeneratePackSidecar(packID string, packBytes []byte, dataShards, parityShards int) (*PackParitySidecar, error) {
	if dataShards <= 0 {
		dataShards = DefaultDataShards
	}
	if parityShards <= 0 {
		parityShards = DefaultParityShards
	}
	enc, err := NewEncoder(dataShards, parityShards)
	if err != nil {
		return nil, err
	}
	shards, err := enc.Split(packBytes)
	if err != nil {
		return nil, err
	}
	if err := enc.Encode(shards); err != nil {
		return nil, err
	}

	digests := make([]string, len(shards))
	for i, s := range shards {
		digests[i] = sha256Hex(s)
	}
	parityOnly := make([][]byte, parityShards)
	for p := 0; p < parityShards; p++ {
		buf := make([]byte, len(shards[dataShards+p]))
		copy(buf, shards[dataShards+p])
		parityOnly[p] = buf
	}

	sc := &PackParitySidecar{
		Version:      SidecarFormatVersion,
		PackID:       packID,
		OriginalSize: len(packBytes),
		DataShards:   dataShards,
		ParityShards: parityShards,
		ShardSize:    len(shards[0]),
		PackSHA256:   sha256Hex(packBytes),
		ShardSHA256:  digests,
		ParityData:   parityOnly,
	}
	sc.HeaderCRC32C = sc.computeHeaderCRC32C()
	return sc, nil
}

// PackRepairResult captures both shard-level and whole-file integrity status
// (including trailing garbage or whole-file length/digest mismatches when all
// covered data shards happen to match).
type PackRepairResult struct {
	Repaired        []byte
	CorruptedShards []int
	SizeMismatch    bool
	DigestMismatch  bool
	NeedsRepair     bool
}

// VerifyAndRepairPack checks packBytes against its authenticated SHA-256 + Reed-Solomon sidecar.
// If the pack is intact, it returns (packBytes, nil, nil).
// If up to ParityShards shards are corrupted or truncated, it repairs them, re-verifies the full
// SHA-256 digest, and returns the repaired pack bytes along with the corrupted shard indices.
func VerifyAndRepairPack(packBytes []byte, sc *PackParitySidecar) ([]byte, []int, error) {
	res, err := VerifyAndRepairPackDetailed(packBytes, sc)
	if err != nil {
		if res != nil {
			return nil, res.CorruptedShards, err
		}
		return nil, nil, err
	}
	return res.Repaired, res.CorruptedShards, nil
}

// VerifyAndRepairPackDetailed checks packBytes against its authenticated SHA-256 + Reed-Solomon
// sidecar, tracking whole-file size and digest mismatches independently of the bad-shard count.
func VerifyAndRepairPackDetailed(packBytes []byte, sc *PackParitySidecar) (*PackRepairResult, error) {
	if err := sc.VerifySidecarIntegrity(); err != nil {
		return nil, err
	}

	sizeMismatch := len(packBytes) != sc.OriginalSize
	digestMismatch := sha256Hex(packBytes) != sc.PackSHA256

	// Fast path: full-pack cryptographic SHA-256 matches and length matches.
	if !sizeMismatch && !digestMismatch {
		return &PackRepairResult{
			Repaired: packBytes,
		}, nil
	}

	enc, err := NewEncoder(sc.DataShards, sc.ParityShards)
	if err != nil {
		return nil, err
	}

	total := sc.DataShards + sc.ParityShards
	shards := make([][]byte, total)
	valid := make([]bool, total)
	var corrupted []int

	// Inspect each data shard against its expected SHA-256 digest.
	for i := 0; i < sc.DataShards; i++ {
		buf := make([]byte, sc.ShardSize)
		start := i * sc.ShardSize
		if start < len(packBytes) {
			end := start + sc.ShardSize
			if end > len(packBytes) {
				end = len(packBytes)
			}
			copy(buf, packBytes[start:end])
		}
		shards[i] = buf
		if sha256Hex(buf) == sc.ShardSHA256[i] {
			valid[i] = true
		} else {
			corrupted = append(corrupted, i)
		}
	}

	// Inspect each parity shard against its expected SHA-256 digest.
	for p := 0; p < sc.ParityShards; p++ {
		idx := sc.DataShards + p
		buf := make([]byte, len(sc.ParityData[p]))
		copy(buf, sc.ParityData[p])
		shards[idx] = buf
		if len(buf) == sc.ShardSize && sha256Hex(buf) == sc.ShardSHA256[idx] {
			valid[idx] = true
		} else {
			corrupted = append(corrupted, idx)
		}
	}

	res := &PackRepairResult{
		CorruptedShards: corrupted,
		SizeMismatch:    sizeMismatch,
		DigestMismatch:  digestMismatch,
		NeedsRepair:     len(corrupted) > 0 || sizeMismatch || digestMismatch,
	}

	if err := enc.Reconstruct(shards, valid); err != nil {
		return res, fmt.Errorf("parity: unrecoverable pack corruption (%d bad shards): %w", len(corrupted), err)
	}

	repaired, err := enc.Join(shards, sc.OriginalSize)
	if err != nil {
		return res, err
	}

	if got := sha256Hex(repaired); got != sc.PackSHA256 {
		return res, fmt.Errorf("parity: post-repair SHA-256 mismatch (got %s, want %s)", got, sc.PackSHA256)
	}
	res.Repaired = repaired
	return res, nil
}

// WriteSidecarFile atomically writes a sidecar to disk.
func WriteSidecarFile(path string, sc *PackParitySidecar) error {
	if err := sc.VerifySidecarIntegrity(); err != nil {
		return err
	}
	raw, err := json.Marshal(sc)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ReadSidecarFile loads and validates a parity sidecar from disk.
func ReadSidecarFile(path string) (*PackParitySidecar, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var sc PackParitySidecar
	if err := json.Unmarshal(raw, &sc); err != nil {
		return nil, fmt.Errorf("parity: parse sidecar %q: %w", path, err)
	}
	if err := sc.VerifySidecarIntegrity(); err != nil {
		return nil, err
	}
	return &sc, nil
}
