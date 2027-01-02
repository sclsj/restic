package archiver

import (
	"crypto/sha256"
	"encoding/binary"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/restic/restic/internal/data"
)

// The canonical input is deliberately bounded. Do not sort or discard unknown names.
// A different order or a short read costs a visit, never a missing update.
const MaxWatchAttributes = 16
const MaxWatchBytes = 16 << 10

func WatchAttributeDigest(size uint64, mtime, ctime time.Time, uid, gid uint32, attrs []data.ExtendedAttribute) ([32]byte, bool) {
	if len(attrs) == 0 || len(attrs) > MaxWatchAttributes || mtime.IsZero() || ctime.IsZero() {
		return [32]byte{}, false
	}
	h := sha256.New()
	var header [40]byte
	binary.BigEndian.PutUint64(header[:8], size)
	binary.BigEndian.PutUint64(header[8:16], uint64(mtime.Unix()))
	binary.BigEndian.PutUint32(header[16:20], uint32(mtime.Nanosecond()))
	binary.BigEndian.PutUint64(header[20:28], uint64(ctime.Unix()))
	binary.BigEndian.PutUint32(header[28:32], uint32(ctime.Nanosecond()))
	binary.BigEndian.PutUint32(header[32:36], uid)
	binary.BigEndian.PutUint32(header[36:40], gid)
	h.Write(header[:])
	left := MaxWatchBytes
	for i, attr := range attrs {
		if len(attr.Name) == 0 || len(attr.Name) > 255 || !utf8.ValidString(attr.Name) || strings.IndexByte(attr.Name, 0) >= 0 || attr.Name == "com.apple.decmpfs" || attr.Name == "com.apple.ResourceFork" || len(attr.Value) > left {
			return [32]byte{}, false
		}
		for _, other := range attrs[:i] {
			if attr.Name == other.Name {
				return [32]byte{}, false
			}
		}
		left -= len(attr.Value)
		header[0] = byte(len(attr.Name))
		binary.BigEndian.PutUint32(header[1:5], uint32(len(attr.Value)))
		h.Write(header[:5])
		h.Write([]byte(attr.Name))
		h.Write(attr.Value)
	}
	return [32]byte(h.Sum(nil)), true
}
