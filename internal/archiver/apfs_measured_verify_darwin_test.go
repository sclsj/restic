//go:build darwin

package archiver

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/restic/restic/internal/data"
	"github.com/restic/restic/internal/repository"
	"github.com/restic/restic/internal/restic"
	"golang.org/x/sync/errgroup"
	"golang.org/x/sys/unix"
)

// TestMeasuredPublished checks an exact CLI snapshot from the disposable
// runner's local repository. The driver keeps src quiescent from the snapshot
// through verification and checks all encrypted packs separately.
func TestMeasuredPublished(t *testing.T) {
	if os.Getenv("RESTIC_EPHEMERAL_MAC") != "1" {
		t.Skip("hosted macOS measured profile")
	}
	id, err := restic.ParseID(os.Getenv("MEASURED_SNAPSHOT"))
	workloadOK(t, err)
	r, _ := repository.TestOpenLocal(t, "repo")
	defer func() { workloadOK(t, r.Close()) }()
	workloadOK(t, r.LoadIndex(t.Context(), restic.NoopTerminalCounterFactory))
	snap, err := data.LoadSnapshot(t.Context(), r, id)
	workloadOK(t, err)
	verifyMeasuredSource(t, r, snap)
	t.Logf("MEASURED_PUBLISHED id=%s tree=%s", id.String(), snap.Tree.String())
}

// verifyMeasuredSource compares the reloaded snapshot with the quiescent APFS
// fixture. Traverse both in name order, keeping only the current directory
// listings and tree readers along the descent. The caller checks the packs
// separately. This pass verifies every persisted reference against the source.
func verifyMeasuredSource(t *testing.T, r *repository.Repository, snap *data.Snapshot) {
	t.Helper()
	start := time.Now()
	root, err := filepath.Abs("src")
	workloadOK(t, err)
	if snap == nil || snap.Tree == nil || snap.Summary == nil || len(snap.Paths) != 1 || snap.Paths[0] != root {
		t.Fatal("missing published tree, summary or expected source")
	}

	// Bound simultaneous open files and hash buffers. A busy verifier
	// recurses synchronously instead of queueing an entire directory tree.
	type worker struct {
		files, dirs, symlinks, hardlinkPaths uint
		logical, blocks, skipped             uint64
		buf                                  []byte
		zeroIDs                              map[uint]restic.ID
	}
	zeros := make([]byte, 8<<20)
	const workers = 5
	pool := make(chan *worker, workers)
	for range workers {
		pool <- &worker{buf: make([]byte, len(zeros)), zeroIDs: map[uint]restic.ID{chunkReadBufSize: restic.Hash(zeros[:chunkReadBufSize])}}
	}
	checkFile := func(w *worker, path string, node *data.Node, st *syscall.Stat_t) (failure error) {
		buf, zeroIDs := w.buf, w.zeroIDs
		if node.Type != data.NodeTypeFile || st.Size < 0 || uint64(st.Size) != node.Size || st.Blocks < 0 || node.Subtree != nil {
			return fmt.Errorf("invalid file metadata at %q", path)
		}
		w.files++
		w.logical += node.Size
		w.blocks += uint64(st.Blocks)
		if st.Nlink > 1 {
			w.hardlinkPaths++
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer func() {
			if err := f.Close(); err != nil && failure == nil {
				failure = err
			}
		}()

		// Consult the kernel independently of the archiver's extent map.
		// Never infer holes from allocated blocks, a clone hint or a blob ID.
		// Read small files and transformed storage through the logical reader.
		seek := st.Size > 4096 && st.Flags&(unix.UF_COMPRESSED|unix.SF_DATALESS) == 0
		var offset, nextData int64
		for _, id := range node.Content {
			length, ok := r.LookupPersistedBlobSize(restic.BlobHandle{Type: restic.DataBlob, ID: id})
			if !ok || length == 0 || length > uint(len(buf)) || int64(length) > st.Size-offset {
				return fmt.Errorf("invalid blob at %q offset %d, length %d", path, offset, length)
			}
			end := offset + int64(length)
			if seek && offset >= nextData {
				nextData, err = unix.Seek(int(f.Fd()), offset, unix.SEEK_DATA)
				if err == unix.ENXIO {
					// The offset is strictly below EOF. No data remains.
					nextData = st.Size
				} else if err != nil || nextData < offset || nextData > st.Size {
					return fmt.Errorf("SEEK_DATA at %q offset %d returned %d, %v", path, offset, nextData, err)
				}
				if nextData > offset {
					hole, err := unix.Seek(int(f.Fd()), offset, unix.SEEK_HOLE)
					if err != nil || hole != offset {
						return fmt.Errorf("unconfirmed hole at %q offset %d, got %d, %v", path, offset, hole, err)
					}
				}
			}
			var want restic.ID
			if end <= nextData {
				want, ok = zeroIDs[length]
				if !ok {
					want = restic.Hash(zeros[:length])
					if len(zeroIDs) < 4096 {
						zeroIDs[length] = want
					}
				}
				w.skipped += uint64(length)
			} else {
				// ReadAt is independent of the seek position. A chunk crossing
				// either end of a hole is always read in its entirety.
				if n, err := f.ReadAt(buf[:length], offset); err != nil || n != int(length) {
					return fmt.Errorf("source read at %q offset %d returned %d/%d, %v", path, offset, n, length, err)
				}
				want = restic.Hash(buf[:length])
			}
			if want != id {
				return fmt.Errorf("content mismatch at %q offset %d length %d", path, offset, length)
			}
			offset = end
		}
		if offset != st.Size {
			return fmt.Errorf("content of %q ends at %d, expected %d", path, offset, st.Size)
		}
		return nil
	}

	group, ctx := errgroup.WithContext(t.Context())
	var walk func(*worker, restic.ID, string) error
	walk = func(w *worker, treeID restic.ID, dir string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		// Readdirnames does not stat each individual entry. Close the
		// directory before descending so descriptor use stays constant.
		names := []string{"src"}
		if dir != "" {
			d, err := os.Open(dir)
			if err != nil {
				return err
			}
			names, err = d.Readdirnames(-1)
			closeErr := d.Close()
			if err != nil {
				return err
			}
			if closeErr != nil {
				return closeErr
			}
			slices.Sort(names)
		}
		tree, err := data.LoadTree(ctx, r, treeID)
		if err != nil {
			return fmt.Errorf("load tree for %q: %v", dir, err)
		}
		i := 0
		for item := range tree {
			n := item.Node
			if item.Error != nil || n == nil || n.Error != "" {
				return fmt.Errorf("incomplete tree entry in %q at %d: %v", dir, i, item.Error)
			}
			if i >= len(names) || n.Name != names[i] {
				return fmt.Errorf("unexpected tree entry %q in %q at %d", n.Name, dir, i)
			}
			i++
			path := filepath.Join(dir, n.Name)
			info, err := os.Lstat(path)
			if err != nil {
				return err
			}
			st := info.Sys().(*syscall.Stat_t)
			if n.Mode != info.Mode() || !n.ModTime.Equal(info.ModTime()) || n.Inode != st.Ino ||
				n.UID != st.Uid || n.GID != st.Gid || !n.ChangeTime.Equal(time.Unix(st.Ctimespec.Unix())) {
				return fmt.Errorf("stale metadata at %q: mode=%v/%v mtime=%v/%v ctime=%v/%v inode=%d/%d uid=%d/%d gid=%d/%d",
					path, n.Mode, info.Mode(), n.ModTime, info.ModTime(), n.ChangeTime, time.Unix(st.Ctimespec.Unix()),
					n.Inode, st.Ino, n.UID, st.Uid, n.GID, st.Gid)
			}
			// SnapshotFS stores the source volume's device for hardlinks.
			// Single-link nodes may omit it, and directories omit link counts.
			if !info.IsDir() && (n.Links != uint64(st.Nlink) || (st.Nlink > 1 && n.DeviceID != uint64(st.Dev))) {
				return fmt.Errorf("hard link identity mismatch at %q", path)
			}
			switch {
			case info.IsDir():
				if n.Type != data.NodeTypeDir || n.Subtree == nil || len(n.Content) != 0 {
					return fmt.Errorf("invalid directory at %q", path)
				}
				w.dirs++
				child := *n.Subtree
				select {
				case other := <-pool:
					group.Go(func() error {
						defer func() { pool <- other }()
						return walk(other, child, path)
					})
				default:
					if err := walk(w, child, path); err != nil {
						return err
					}
				}
			case info.Mode().IsRegular():
				if err := checkFile(w, path, n, st); err != nil {
					return err
				}
			case info.Mode()&os.ModeSymlink != 0:
				target, err := os.Readlink(path)
				if err != nil || n.Type != data.NodeTypeSymlink || n.LinkTarget != target || n.Subtree != nil || len(n.Content) != 0 {
					return fmt.Errorf("symlink mismatch at %q: %v", path, err)
				}
				w.symlinks++
			default:
				return fmt.Errorf("unexpected source type %v at %q", info.Mode(), path)
			}
		}
		if i != len(names) {
			return fmt.Errorf("missing tree entry %q in %q", names[i], dir)
		}
		return nil
	}
	main := <-pool
	group.Go(func() error { return walk(main, *snap.Tree, "") })
	workloadOK(t, group.Wait())
	pool <- main
	close(pool)
	var files, dirs, symlinks, hardlinkPaths uint
	var logical, blocks, skipped uint64
	for w := range pool {
		files += w.files
		dirs += w.dirs
		symlinks += w.symlinks
		hardlinkPaths += w.hardlinkPaths
		logical += w.logical
		blocks += w.blocks
		skipped += w.skipped
	}
	s := snap.Summary
	if files != s.TotalFilesProcessed || files != s.FilesNew+s.FilesChanged+s.FilesUnmodified ||
		dirs != s.DirsNew+s.DirsChanged+s.DirsUnmodified || logical != s.TotalBytesProcessed {
		t.Fatalf("source files=%d dirs=%d logical=%d disagree with published summary %+v", files, dirs, logical, s)
	}
	// Both logical bytes and st_blocks count each regular path, including
	// aliases. These totals do not measure unique physical storage on APFS.
	t.Logf("MEASURED_VERIFY files=%d dirs=%d symlinks=%d logical=%d blocks_512_by_path=%d hardlink_paths=%d hole_bytes_skipped=%d seconds=%.3f",
		files, dirs, symlinks, logical, blocks, hardlinkPaths, skipped, time.Since(start).Seconds())
}

// Catch verifier regressions before the multi-hour profile reaches its oracle.
func TestAPFSMeasuredVerifier(t *testing.T) {
	t.Chdir(t.TempDir())
	workloadOK(t, os.MkdirAll("src/empty", 0700))
	workloadOK(t, os.WriteFile("src/zero", nil, 0600))
	workloadWrite(t, "src/image", 0, []byte("first"))
	workloadWrite(t, "src/image", 2<<20, []byte("second"))
	workloadOK(t, os.Truncate("src/image", 4<<20+17))
	workloadOK(t, os.Link("src/image", "src/alias"))
	workloadOK(t, os.Symlink("missing", "src/dangling"))
	r, b := workloadRepo(t)
	snap, _ := workloadRun(t, r, b, nil, Options{APFSSparse: true, ForceReadFiles: true}, "forced", "verify")
	verifyMeasuredSource(t, r, snap)
}
