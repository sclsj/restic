//go:build darwin || linux

package archiver

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"hash/maphash"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/restic/restic/internal/data"
	"github.com/restic/restic/internal/fs"
)

// LegacyAudit covers selected regular files only. A WAL has no inventory of
// directories or symlinks, and says nothing about remote pack readability.
type LegacyAudit struct {
	Records, Duplicates, Selected, Matched, Missing, Different, Unvisited, SourceErrors uint64
}

type legacyIndex struct {
	f    *os.File
	seed maphash.Seed
	locs map[uint64]journalLocation
	buf  []byte
}

// cap applies to a single encoded record, not to the entire WAL.
const maxAuditFrame = 256 << 20

func auditFrame(r *bufio.Reader) ([]byte, error) {
	line, err := r.ReadSlice('\n')
	if err != bufio.ErrBufferFull {
		return line, err
	}
	out := append([]byte(nil), line...)
	for err == bufio.ErrBufferFull {
		line, err = r.ReadSlice('\n')
		if len(out)+len(line) > maxAuditFrame {
			return nil, fmt.Errorf("WAL frame exceeds audit limit")
		}
		out = append(out, line...)
	}
	return out, err
}

// A hash only locates a candidate. Recheck CRC, both paths and the full node
// from the held descriptor. No filename from the WAL is opened on the source.
func (x *legacyIndex) read(loc journalLocation) (journalEntry, error) {
	if cap(x.buf) < loc.size {
		x.buf = make([]byte, loc.size)
	}
	b := x.buf[:loc.size]
	if _, err := x.f.ReadAt(b, loc.offset); err != nil {
		return journalEntry{}, err
	}
	var e journalEntry
	if json.Unmarshal(journalPayload(b), &e) != nil || e.Kind != "file" || e.Path != e.SourcePath || e.Node == nil || e.Node.Type != data.NodeTypeFile || e.Node.Name != filepath.Base(e.Path) {
		return journalEntry{}, fmt.Errorf("invalid file record at byte %d", loc.offset)
	}
	if cap(x.buf) > 1<<20 {
		x.buf = nil
	}
	return e, nil
}

func (x *legacyIndex) build(ctx context.Context, r *bufio.Reader, offset int64, root string, s *LegacyAudit) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		line, err := auditFrame(r)
		if err == io.EOF && len(line) == 0 {
			return nil
		}
		if err != nil {
			return fmt.Errorf("incomplete record at byte %d: %w", offset, err)
		}
		raw := bytes.TrimRight(line, "\r\n")
		loc := journalLocation{offset, len(raw)}
		offset += int64(len(line))
		if len(raw) == 0 {
			continue
		}
		var e struct {
			Kind, Path string
			Source     string `json:"source_path"`
		}
		payload := journalPayload(raw)
		if !utf8.Valid(payload) || json.Unmarshal(payload, &e) != nil {
			return fmt.Errorf("invalid WAL frame at byte %d", loc.offset)
		}
		switch e.Kind {
		case "pack", "upload_session":
			continue
		case "file":
		default:
			return fmt.Errorf("unexpected WAL record at byte %d", loc.offset)
		}
		if !strings.HasPrefix(e.Path, root+"/") || filepath.Clean(e.Path) != e.Path || strings.IndexByte(e.Path, 0) >= 0 || e.Path != e.Source {
			return fmt.Errorf("invalid source path at byte %d", loc.offset)
		}
		key := maphash.String(x.seed, e.Path)
		if old, ok := x.locs[key]; ok {
			prev, err := x.read(old)
			if err != nil {
				return err
			}
			if prev.Path != e.Path {
				return fmt.Errorf("journal index collision at byte %d", loc.offset)
			}
			s.Duplicates++
		}
		x.locs[key] = loc
		s.Records++
	}
}

func auditMetadata(fi *fs.ExtendedFileInfo, n *data.Node) bool {
	const mask = os.ModePerm | os.ModeType | os.ModeSetuid | os.ModeSetgid | os.ModeSticky
	if n.Error != "" || fi.Size < 0 || uint64(fi.Size) != n.Size || fi.Inode == 0 || fi.Inode != n.Inode || fi.Links != n.Links ||
		fi.Mode&mask != n.Mode || fi.UID != n.UID || fi.GID != n.GID || !fi.ModTime.Equal(n.ModTime) || !fi.ChangeTime.Equal(n.ChangeTime) {
		return false
	}
	if n.Size != 0 && len(n.Content) == 0 && n.GenericAttributes[data.TypeDarwinSparseExtents] == nil {
		return false
	}
	for _, id := range n.Content {
		if id.IsNull() {
			return false
		}
	}
	return true
}

// AuditLegacyJournal uses the same scanner and selection functions as backup.
// The caller verifies the mounted snapshot and supplies the expected header.
// Ignore no source errors and never turn a partial walk into a clean report.
func AuditLegacyJournal(ctx context.Context, path string, expected ResumeHeader, scanner Scanner, report func(string, string)) (LegacyAudit, error) {
	var s LegacyAudit
	f, err := openLegacyFile(path)
	if err != nil {
		return s, err
	}
	defer f.Close()
	before, err := f.Stat()
	if err != nil {
		return s, err
	}
	r := bufio.NewReaderSize(f, 256<<10)
	h, off, err := legacyPrefix(r)
	if err != nil {
		return s, err
	}
	if h != expected {
		return s, fmt.Errorf("journal identity changed")
	}
	x := legacyIndex{f: f, seed: maphash.MakeSeed(), locs: make(map[uint64]journalLocation)}
	if err = x.build(ctx, r, off, h.VolumePath, &s); err != nil {
		return s, err
	}
	if s.Records == 0 {
		return s, fmt.Errorf("journal has no file records")
	}
	selected := scanner.Select
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var failed error
	scanner.Select = func(p string, fi *fs.ExtendedFileInfo, source fs.FS) bool {
		if !selected(p, fi, source) {
			return false
		}
		if !fi.Mode.IsRegular() {
			return true
		}
		s.Selected++
		key := maphash.String(x.seed, p)
		loc, ok := x.locs[key]
		if !ok {
			s.Missing++
			report("absent-from-wal", p)
			return true
		}
		e, err := x.read(loc)
		if err != nil || e.Path != p {
			failed = fmt.Errorf("invalid or colliding WAL entry at byte %d", loc.offset)
			cancel()
			return false
		}
		delete(x.locs, key)
		if !auditMetadata(fi, e.Node) {
			s.Different++
			report("metadata-or-layout", p)
		} else {
			s.Matched++
		}
		return true
	}
	scanner.Error = func(p string, _ error) error { s.SourceErrors++; report("source-error", p); return nil }
	err = scanner.Scan(ctx, []string{h.VolumePath})
	if failed != nil {
		return s, failed
	}
	if err != nil {
		return s, err
	}
	if err = ctx.Err(); err != nil {
		return s, err
	}
	for _, loc := range x.locs {
		if err = ctx.Err(); err != nil {
			return s, err
		}
		e, err := x.read(loc)
		if err != nil {
			return s, err
		}
		s.Unvisited++
		report("wal-only", e.Path)
	}
	after, err := f.Stat()
	if err != nil {
		return s, err
	}
	current, err := os.Lstat(path)
	if err != nil || !os.SameFile(before, current) || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
		return s, fmt.Errorf("journal changed during audit")
	}
	if s.Missing+s.Different+s.Unvisited+s.SourceErrors != 0 {
		return s, fmt.Errorf("regular-file audit found discrepancies or inaccessible paths")
	}
	return s, nil
}
