package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"

	"github.com/restic/restic/internal/repository/crypto"
)

const indexedFrame = 1 << 20

// Each authenticated frame binds a unique image, position, and total size.
// The image ID and exact size come from the separately authenticated head.
// Never open a partial output as a database.
func copyIndexedImage(ctx context.Context, k *crypto.Key, dst io.Writer, src io.Reader, image [32]byte, size int64, seal bool) error {
	if image == [32]byte{} || size <= 0 || size > 8<<30 {
		return errors.New("invalid indexed image identity or size")
	}
	header := append([]byte("restic-indexed-image-v1\x00"), image[:]...)
	header = binary.BigEndian.AppendUint64(header, uint64(size))
	header = binary.BigEndian.AppendUint64(header, 0)
	buf := make([]byte, len(header)+indexedFrame+crypto.Extension)
	for offset := int64(0); offset < size; offset += indexedFrame {
		if err := ctx.Err(); err != nil {
			return err
		}
		binary.BigEndian.PutUint64(header[len(header)-8:], uint64(offset))
		n := len(header) + int(min(size-offset, indexedFrame))
		var out []byte
		if seal {
			copy(buf, header)
			if _, err := io.ReadFull(src, buf[len(header):n]); err != nil {
				return err
			}
			nonce := crypto.NewRandomNonce()
			out = k.Seal(append([]byte(nil), nonce...), nonce, buf[:n], nil)
		} else {
			if _, err := io.ReadFull(src, buf[:n+crypto.Extension]); err != nil {
				return err
			}
			ns := k.NonceSize()
			plain, err := k.Open(nil, buf[:ns], buf[ns:n+crypto.Extension], nil)
			if err != nil || !bytes.HasPrefix(plain, header) {
				return errors.New("indexed image authentication failed")
			}
			out = plain[len(header):]
		}
		written, err := dst.Write(out)
		if err != nil {
			return err
		}
		if written != len(out) {
			return io.ErrShortWrite
		}
	}
	if n, err := src.Read(buf[:1]); n != 0 || err != io.EOF {
		return errors.New("unexpected indexed image trailer")
	}
	return ctx.Err()
}
