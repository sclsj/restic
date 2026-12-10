package restorer

import (
	"io"

	"github.com/restic/restic/internal/apfs"
	"github.com/restic/restic/internal/errors"
)

const sparseVerifyChunkSize = 64 * 1024

// verifySparseHolesZero verifies the complete logical contents of every hole.
func verifySparseHolesZero(r io.ReaderAt, extents []apfs.Extent, target string, _ bool) error {
	buf := make([]byte, sparseVerifyChunkSize)

	checkRange := func(start, length int64) error {
		pos := start
		end := start + length
		for pos < end {
			n := int64(len(buf))
			if end-pos < n {
				n = end - pos
			}
			readN, err := r.ReadAt(buf[:n], pos)
			if err != nil && err != io.EOF {
				return err
			}
			for i := 0; i < readN; i++ {
				if buf[i] != 0 {
					return errors.Errorf("Unexpected non-zero byte in sparse hole of %q at offset %d", target, pos+int64(i))
				}
			}
			if int64(readN) < n {
				return errors.Errorf("Short read in sparse hole of %q at offset %d", target, pos)
			}
			pos += int64(readN)
		}
		return nil
	}

	for _, ext := range extents {
		if !ext.IsHole || ext.Length <= 0 {
			continue
		}
		if err := checkRange(ext.LogicalOffset, ext.Length); err != nil {
			return err
		}
	}

	return nil
}
