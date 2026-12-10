package parity

import (
	"errors"
	"fmt"
)

// GF(2^8) arithmetic using the standard Reed-Solomon irreducible polynomial
// x^8 + x^4 + x^3 + x^2 + 1 (0x11d) with primitive element 2.
const gfPoly = 0x11d

var (
	gfExp [512]byte
	gfLog [256]byte
)

func init() {
	x := 1
	for i := 0; i < 255; i++ {
		gfExp[i] = byte(x)
		gfLog[x] = byte(i)
		x <<= 1
		if x&0x100 != 0 {
			x ^= gfPoly
		}
	}
	for i := 255; i < 512; i++ {
		gfExp[i] = gfExp[i-255]
	}
}

func gfMul(a, b byte) byte {
	if a == 0 || b == 0 {
		return 0
	}
	return gfExp[int(gfLog[a])+int(gfLog[b])]
}

func gfInv(a byte) byte {
	if a == 0 {
		panic("parity: division by zero in GF(2^8)")
	}
	return gfExp[255-int(gfLog[a])]
}

// gfMulAddSlice performs dst[i] ^= coeff * src[i] over GF(2^8).
func gfMulAddSlice(dst, src []byte, coeff byte) {
	if coeff == 0 {
		return
	}
	if coeff == 1 {
		for i := range dst {
			dst[i] ^= src[i]
		}
		return
	}
	logC := int(gfLog[coeff])
	for i := range dst {
		s := src[i]
		if s != 0 {
			dst[i] ^= gfExp[int(gfLog[s])+logC]
		}
	}
}

// Encoder implements systematic Cauchy Reed-Solomon erasure coding over GF(2^8).
// Because every square submatrix of a Cauchy matrix is guaranteed invertible in GF(2^8),
// any combination of up to ParityShards missing or corrupted shards can be reconstructed.
type Encoder struct {
	DataShards   int
	ParityShards int
	TotalShards  int
	// matrix is TotalShards x DataShards: top DataShards rows are I_k,
	// bottom ParityShards rows are a Cauchy matrix C[i][j] = inv((k+i) ^ j).
	matrix [][]byte
}

// NewEncoder constructs a systematic Cauchy Reed-Solomon encoder for (dataShards, parityShards).
func NewEncoder(dataShards, parityShards int) (*Encoder, error) {
	if dataShards < 1 || parityShards < 1 {
		return nil, errors.New("parity: dataShards and parityShards must both be >= 1")
	}
	total := dataShards + parityShards
	if total > 255 {
		return nil, fmt.Errorf("parity: total shards %d exceeds GF(2^8) maximum of 255", total)
	}

	mat := make([][]byte, total)
	for r := 0; r < dataShards; r++ {
		row := make([]byte, dataShards)
		row[r] = 1
		mat[r] = row
	}
	for p := 0; p < parityShards; p++ {
		row := make([]byte, dataShards)
		x := byte(dataShards + p)
		for c := 0; c < dataShards; c++ {
			y := byte(c)
			row[c] = gfInv(x ^ y)
		}
		mat[dataShards+p] = row
	}

	return &Encoder{
		DataShards:   dataShards,
		ParityShards: parityShards,
		TotalShards:  total,
		matrix:       mat,
	}, nil
}

// Split partitions data into DataShards equal-sized slices (zero-padded as needed)
// and appends ParityShards empty buffers ready for Encode.
func (e *Encoder) Split(data []byte) ([][]byte, error) {
	shardSize := (len(data) + e.DataShards - 1) / e.DataShards
	if shardSize == 0 {
		shardSize = 1
	}

	shards := make([][]byte, e.TotalShards)
	for i := 0; i < e.DataShards; i++ {
		buf := make([]byte, shardSize)
		start := i * shardSize
		if start < len(data) {
			end := start + shardSize
			if end > len(data) {
				end = len(data)
			}
			copy(buf, data[start:end])
		}
		shards[i] = buf
	}
	for i := e.DataShards; i < e.TotalShards; i++ {
		shards[i] = make([]byte, shardSize)
	}
	return shards, nil
}

// Encode populates shards[DataShards:] with Reed-Solomon parity computed from shards[:DataShards].
func (e *Encoder) Encode(shards [][]byte) error {
	if len(shards) != e.TotalShards {
		return fmt.Errorf("parity: expected %d shards, got %d", e.TotalShards, len(shards))
	}
	shardSize := len(shards[0])
	if shardSize == 0 {
		return errors.New("parity: shard size must be > 0")
	}
	for i, s := range shards {
		if len(s) != shardSize {
			return fmt.Errorf("parity: shard %d size %d != %d", i, len(s), shardSize)
		}
	}

	for p := 0; p < e.ParityShards; p++ {
		dst := shards[e.DataShards+p]
		clear(dst)
		row := e.matrix[e.DataShards+p]
		for c := 0; c < e.DataShards; c++ {
			gfMulAddSlice(dst, shards[c], row[c])
		}
	}
	return nil
}

// Verify checks whether the parity shards match the data shards.
func (e *Encoder) Verify(shards [][]byte) (bool, error) {
	if len(shards) != e.TotalShards {
		return false, fmt.Errorf("parity: expected %d shards, got %d", e.TotalShards, len(shards))
	}
	shardSize := len(shards[0])
	if shardSize == 0 {
		return false, errors.New("parity: shard size must be > 0")
	}
	check := make([]byte, shardSize)
	for p := 0; p < e.ParityShards; p++ {
		clear(check)
		row := e.matrix[e.DataShards+p]
		for c := 0; c < e.DataShards; c++ {
			if len(shards[c]) != shardSize {
				return false, fmt.Errorf("parity: shard %d size mismatch", c)
			}
			gfMulAddSlice(check, shards[c], row[c])
		}
		if len(shards[e.DataShards+p]) != shardSize {
			return false, fmt.Errorf("parity: parity shard %d size mismatch", p)
		}
		for i := 0; i < shardSize; i++ {
			if check[i] != shards[e.DataShards+p][i] {
				return false, nil
			}
		}
	}
	return true, nil
}

// Reconstruct recovers all shards where valid[i] == false using any DataShards valid shards.
func (e *Encoder) Reconstruct(shards [][]byte, valid []bool) error {
	if len(shards) != e.TotalShards || len(valid) != e.TotalShards {
		return fmt.Errorf("parity: expected %d shards and validity flags", e.TotalShards)
	}

	validIndices := make([]int, 0, e.DataShards)
	shardSize := 0
	for i := 0; i < e.TotalShards; i++ {
		if valid[i] {
			if len(shards[i]) == 0 {
				return fmt.Errorf("parity: valid shard %d is empty", i)
			}
			if shardSize == 0 {
				shardSize = len(shards[i])
			} else if len(shards[i]) != shardSize {
				return fmt.Errorf("parity: valid shard %d size %d != %d", i, len(shards[i]), shardSize)
			}
			if len(validIndices) < e.DataShards {
				validIndices = append(validIndices, i)
			}
		}
	}
	if len(validIndices) < e.DataShards {
		return fmt.Errorf("parity: only %d valid shards available; need at least %d to reconstruct", len(validIndices), e.DataShards)
	}

	// Fast path: all data shards are valid; only recompute missing parity shards.
	allDataValid := true
	for i := 0; i < e.DataShards; i++ {
		if !valid[i] {
			allDataValid = false
			break
		}
	}
	if allDataValid {
		for i := e.DataShards; i < e.TotalShards; i++ {
			if !valid[i] {
				shards[i] = make([]byte, shardSize)
			}
		}
		return e.Encode(shards)
	}

	// Build submatrix of the first DataShards valid rows and invert it over GF(2^8).
	sub := make([][]byte, e.DataShards)
	validShards := make([][]byte, e.DataShards)
	for r, idx := range validIndices {
		row := make([]byte, e.DataShards)
		copy(row, e.matrix[idx])
		sub[r] = row
		validShards[r] = shards[idx]
	}

	inv, err := invertMatrixGF(sub)
	if err != nil {
		return err
	}

	// Reconstruct any missing data shards.
	for d := 0; d < e.DataShards; d++ {
		if valid[d] {
			continue
		}
		out := make([]byte, shardSize)
		for c := 0; c < e.DataShards; c++ {
			gfMulAddSlice(out, validShards[c], inv[d][c])
		}
		shards[d] = out
	}

	// Reconstruct any missing parity shards from the now-complete data shards.
	for p := 0; p < e.ParityShards; p++ {
		idx := e.DataShards + p
		if valid[idx] {
			continue
		}
		out := make([]byte, shardSize)
		row := e.matrix[idx]
		for c := 0; c < e.DataShards; c++ {
			gfMulAddSlice(out, shards[c], row[c])
		}
		shards[idx] = out
	}

	return nil
}

// Join concatenates the first DataShards slices and trims to origSize bytes.
func (e *Encoder) Join(shards [][]byte, origSize int) ([]byte, error) {
	if len(shards) < e.DataShards {
		return nil, fmt.Errorf("parity: need at least %d shards to join", e.DataShards)
	}
	if origSize < 0 {
		return nil, errors.New("parity: negative original size")
	}
	out := make([]byte, 0, origSize)
	rem := origSize
	for i := 0; i < e.DataShards && rem > 0; i++ {
		chunk := shards[i]
		if len(chunk) > rem {
			chunk = chunk[:rem]
		}
		out = append(out, chunk...)
		rem -= len(chunk)
	}
	if len(out) != origSize {
		return nil, fmt.Errorf("parity: joined %d bytes, expected %d", len(out), origSize)
	}
	return out, nil
}

// invertMatrixGF computes the inverse of an n x n matrix over GF(2^8) via Gauss-Jordan elimination.
func invertMatrixGF(m [][]byte) ([][]byte, error) {
	n := len(m)
	aug := make([][]byte, n)
	for r := 0; r < n; r++ {
		row := make([]byte, 2*n)
		copy(row[:n], m[r])
		row[n+r] = 1
		aug[r] = row
	}

	for col := 0; col < n; col++ {
		pivot := -1
		for r := col; r < n; r++ {
			if aug[r][col] != 0 {
				pivot = r
				break
			}
		}
		if pivot == -1 {
			return nil, errors.New("parity: singular GF(2^8) matrix")
		}
		if pivot != col {
			aug[col], aug[pivot] = aug[pivot], aug[col]
		}

		invPivot := gfInv(aug[col][col])
		if invPivot != 1 {
			for j := col; j < 2*n; j++ {
				aug[col][j] = gfMul(aug[col][j], invPivot)
			}
		}

		for r := 0; r < n; r++ {
			if r == col {
				continue
			}
			factor := aug[r][col]
			if factor == 0 {
				continue
			}
			for j := col; j < 2*n; j++ {
				aug[r][j] ^= gfMul(factor, aug[col][j])
			}
		}
	}

	inv := make([][]byte, n)
	for r := 0; r < n; r++ {
		row := make([]byte, n)
		copy(row, aug[r][n:])
		inv[r] = row
	}
	return inv, nil
}
