package archiver

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"hash"
	"io"
	"os"
	"sync"

	"github.com/restic/restic/internal/apfs"
	"github.com/restic/restic/internal/data"
	"github.com/restic/restic/internal/debug"
	"github.com/restic/restic/internal/errors"
	"github.com/restic/restic/internal/fs"
	"github.com/restic/restic/internal/restic"
	"golang.org/x/sync/errgroup"
)

const chunkReadBufSize = 512 * 1024 // matches chunker internal read buffer size

// fileSaver concurrently saves incoming files to the repo.
type fileSaver struct {
	uploader restic.BlobSaverAsync

	chunkerFactory restic.ChunkerFactory

	ch chan<- saveFileJob

	CompleteBlob func(bytes uint64)

	NodeFromFileInfo func(snPath, filename string, meta toNoder, ignoreXattrListError bool) (*data.Node, error)

	// macOS 12 APFS & Resumable Backup extensions
	APFSSparse       bool
	APFSCloneCache   *apfs.CloneExtentCache
	ResumeJournal    *ResumeJournal
	VerifyNodeContent func(*data.Node) bool
	Abs              func(string) (string, error)
}

// newFileSaver returns a new file saver. A worker pool with fileWorkers is
// started, it is stopped when ctx is cancelled.
func newFileSaver(ctx context.Context, wg *errgroup.Group, uploader restic.BlobSaverAsync, chunkerFactory restic.ChunkerFactory, fileWorkers uint) *fileSaver {
	ch := make(chan saveFileJob)
	debug.Log("new file saver with %v file workers", fileWorkers)

	s := &fileSaver{
		uploader:       uploader,
		chunkerFactory: chunkerFactory,
		ch:             ch,

		CompleteBlob: func(uint64) {},
	}

	for range fileWorkers {
		wg.Go(func() error {
			s.worker(ctx, ch)
			return nil
		})
	}

	return s
}

func (s *fileSaver) TriggerShutdown() {
	close(s.ch)
}

// fileCompleteFunc is called when the file has been saved.
type fileCompleteFunc func(*data.Node, ItemStats)

// Save stores the file f and returns the data once it has been completed. The
// file is closed by Save. completeReading is only called if the file was read
// successfully. complete is always called. If completeReading is called, then
// this will always happen before calling complete. The callbacks must not block.
func (s *fileSaver) Save(ctx context.Context, snPath string, target string, file fs.File, start func(), completeReading func(), complete fileCompleteFunc) futureNode {
	fn, ch := newFutureNode()
	job := saveFileJob{
		snPath: snPath,
		target: target,
		file:   file,
		ch:     ch,

		start:           start,
		completeReading: completeReading,
		complete:        complete,
	}

	select {
	case s.ch <- job:
	case <-ctx.Done():
		debug.Log("not sending job, context is cancelled: %v", ctx.Err())
		_ = file.Close()
		ch <- futureNodeResult{snPath:snPath,target:target,err:ctx.Err()}
		close(ch)
	}

	return fn
}

type saveFileJob struct {
	snPath string
	target string
	file   fs.File
	ch     chan<- futureNodeResult

	start           func()
	completeReading func()
	complete        fileCompleteFunc
}

type fileChunkState struct {
	readBuf []byte
	bpos    uint
	bmax    uint
	closed  bool
}

func (s *fileChunkState) reset() {
	s.bpos = 0
	s.bmax = 0
	s.closed = false
}

// readNextChunk reads from rd and returns the next chunk of data. io.EOF is
// returned when all chunks have been read.
func (s *fileChunkState) readNextChunk(rd io.Reader, chnker restic.Chunker, data []byte) ([]byte, error) {
	data = data[:0]
	for {
		if s.bpos >= s.bmax {
			n, err := io.ReadFull(rd, s.readBuf)

			if err == io.ErrUnexpectedEOF {
				err = nil
			}

			// io.EOF only happens when the end of the file has been reached.
			// If this is the case, we need to return the data we have read so far.
			if err == io.EOF && !s.closed {
				s.closed = true

				if len(data) > 0 {
					return data, nil
				}
			}

			if err != nil {
				return nil, err
			}

			s.bpos = 0
			s.bmax = uint(n)
		}

		split := chnker.NextSplitPoint(s.readBuf[s.bpos:s.bmax])
		if split == -1 {
			data = append(data, s.readBuf[s.bpos:s.bmax]...)
			s.bpos = s.bmax
		} else {
			data = append(data, s.readBuf[s.bpos:s.bpos+uint(split)]...)
			s.bpos += uint(split)
			return data, nil
		}
	}
}

// osFileProvider is implemented by *fs.localFile to expose the underlying *os.File
// for platform-specific APFS extent inspection (SEEK_DATA/SEEK_HOLE, F_LOG2PHYS_EXT).
type osFileProvider interface {
	OSFile() *os.File
}

// saveFile stores the file f in the repo, then closes it.
func (s *fileSaver) saveFile(ctx context.Context, chnker restic.Chunker, chunkState *fileChunkState, snPath string, target string, f fs.File, start func(), finishReading func(), finish func(res futureNodeResult)) {
	start()

	fnr := futureNodeResult{
		snPath: snPath,
		target: target,
	}
	var lock sync.Mutex
	remaining := 0
	isCompleted := false

	var absSource string
	var rawDeviceID uint64
	if s.Abs != nil {
		if abs, aErr := s.Abs(target); aErr == nil {
			absSource = abs
		}
	}

	completeBlob := func() {
		lock.Lock()
		defer lock.Unlock()

		remaining--
		if remaining == 0 && fnr.err == nil {
			if isCompleted {
				panic("completed twice")
			}
			for _, id := range fnr.node.Content {
				if id.IsNull() {
					panic("completed file with null ID")
				}
			}
			if s.ResumeJournal != nil && absSource != "" {
				_ = s.ResumeJournal.RecordCompletedFile(snPath, absSource, rawDeviceID, fnr.node)
			}
			isCompleted = true
			finish(fnr)
		}
	}
	completeError := func(err error) {
		lock.Lock()
		defer lock.Unlock()

		if fnr.err == nil {
			if isCompleted {
				panic("completed twice")
			}
			isCompleted = true
			fnr.err = fmt.Errorf("failed to save %q: %w", target, err)
			fnr.node = nil
			fnr.stats = ItemStats{}
			finish(fnr)
		}
	}

	debug.Log("%v", snPath)

	node, err := s.NodeFromFileInfo(snPath, target, f, false)
	if err != nil {
		_ = f.Close()
		completeError(err)
		return
	}

	if node.Type != data.NodeTypeFile {
		_ = f.Close()
		completeError(errors.Errorf("node type %q is wrong", node.Type))
		return
	}

	// Archive DeviceID may be normalized or zero for non-hardlinked files.
	// The live descriptor identity is the only valid device proof for WAL
	// authorization and APFS extent maps. Failed stat disables these shortcuts.
	if s.ResumeJournal!=nil || s.APFSSparse || s.APFSCloneCache!=nil {
		if fi,statErr:=f.Stat();statErr==nil {rawDeviceID=fi.DeviceID}
	}

	// Resumable backup fast-path: ONLY reuse a journaled Node when the file is proven
	// to come from the exact same bound immutable APFS snapshot, same device, same
	// canonical source path, matching size/inode, AND all referenced blobs exist in the index.
	if s.ResumeJournal != nil && absSource != "" {
		if prevNode, ok := s.ResumeJournal.LookupCompletedFile(snPath, absSource, rawDeviceID); ok &&
			prevNode.Size == node.Size && prevNode.Inode == node.Inode && prevNode.DeviceID == node.DeviceID {
			// The layout verifier checks every referenced blob and its size in
			// one pass, including the stored extents of legacy sparse files.
			if s.VerifyNodeContent != nil && s.VerifyNodeContent(prevNode) {
				_ = f.Close()
				fnr.node = prevNode
				finishReading()
				finish(fnr)
				return
			}
			debug.Log("resume: missing blob or invalid layout for %q; re-reading", snPath)
		}
	}

	// APFS sparse & clonefile fast-path: inspect SEEK_DATA/SEEK_HOLE and F_LOG2PHYS_EXT
	// extents on macOS 12. Unallocated sparse zero holes (e.g. 88 GiB in a 128 GiB VM)
	// are recorded as compact darwin.sparse_extents metadata and never read or uploaded;
	// unmodified cloned physical extents reuse cached chunk IDs directly.
	if s.APFSSparse || s.APFSCloneCache != nil {
		if prov, ok := f.(osFileProvider); ok {
			if osFile := prov.OSFile(); osFile != nil {
				if extentMap, qErr := apfs.QueryExtents(osFile); qErr == nil && extentMap != nil && extentMap.Validate()==nil && uint64(extentMap.LogicalSize)==node.Size && rawDeviceID!=0 && extentMap.DeviceID==rawDeviceID && extentMap.Inode==node.Inode && (s.APFSSparse || extentMap.HoleBytes==0) && (extentMap.HoleBytes > 0 || s.APFSCloneCache != nil) {
					if extentMap.HoleBytes > 0 {
						if node.GenericAttributes == nil {
							node.GenericAttributes = make(map[data.GenericAttributeType]json.RawMessage)
						}
						node.GenericAttributes[data.TypeDarwinSparse] = json.RawMessage("true")
					}
					okExt := s.saveAPFSExtents(ctx, chnker, chunkState, osFile, extentMap, node, &fnr, &lock, completeError, completeBlob)
					_ = f.Close()
					if !okExt {
						return
					}
					if s.ResumeJournal != nil && absSource != "" {
						_ = s.ResumeJournal.RecordCompletedFile(snPath, absSource, rawDeviceID, node)
					}
					fnr.node = node
					finishReading()
					finish(fnr)
					return
				}
			}
		}
	}

	chnker.Reset()
	chunkState.reset()

	node.Content = []restic.ID{}
	node.Size = 0
	var idx int
	var reader io.Reader = f
	dense, _ := f.(*indexedDenseFile)
	for {
		if dense != nil {
			id, length, err := dense.take(ctx, int64(node.Size))
			if err != nil {
				_ = f.Close()
				completeError(err)
				return
			}
			if length != 0 {
				lock.Lock()
				node.Content = append(node.Content, id)
				lock.Unlock()
				node.Size += uint64(length)
				s.CompleteBlob(uint64(length))
				chnker.Reset()
				chunkState.reset()
				reader = io.NewSectionReader(dense.source, int64(node.Size), dense.b.LogicalSize-int64(node.Size))
				continue
			}
		}
		buf := s.uploader.BlobBufferPool().Get()
		chunkData, err := chunkState.readNextChunk(reader, chnker, buf.Data)
		if err == io.EOF {
			buf.Release()
			break
		}
		if err != nil {
			buf.Release()
			_ = f.Close()
			completeError(err)
			return
		}

		// put result buffer back for later reuse
		buf.Data = chunkData
		chunkSize := len(buf.Data)
		node.Size += uint64(chunkSize)
		if dense != nil { dense.stats.rechunked.Add(uint64(chunkSize)) }

		// test if the context has been cancelled, return the error
		if ctx.Err() != nil {
			buf.Release()
			_ = f.Close()
			completeError(ctx.Err())
			return
		}

		// add a place to store the saveBlob result
		lock.Lock()
		pos := len(node.Content)
		node.Content = append(node.Content, restic.ID{})
		lock.Unlock()

		s.uploader.SaveBlobAsync(ctx, restic.DataBlob, buf, restic.ID{}, false, func(newID restic.ID, known bool, sizeInRepo int, err error) {
			if err != nil {
				completeError(err)
				return
			}

			lock.Lock()
			if !known {
				fnr.stats.DataBlobs++
				fnr.stats.DataSize += uint64(chunkSize)
				fnr.stats.DataSizeInRepo += uint64(sizeInRepo)
			}
			node.Content[pos] = newID
			lock.Unlock()

			completeBlob()
		})
		idx++

		// test if the context has been cancelled, return the error
		if ctx.Err() != nil {
			_ = f.Close()
			completeError(ctx.Err())
			return
		}

		s.CompleteBlob(uint64(chunkSize))
	}

	err = f.Close()
	if err != nil {
		completeError(err)
		return
	}

	fnr.node = node
	lock.Lock()
	// require one additional completeFuture() call to ensure that the future only completes
	// after reaching the end of this method
	remaining += idx + 1
	lock.Unlock()
	finishReading()
	completeBlob()
}

// saveAPFSExtents streams only allocated APFS data extents, skipping sparse zero holes
// and short-circuiting cloned physical extents via CloneExtentCache.
func (s *fileSaver) saveAPFSExtents(
	ctx context.Context,
	chnker restic.Chunker,
	chunkState *fileChunkState,
	f *os.File,
	em *apfs.ExtentMap,
	node *data.Node,
	fnr *futureNodeResult,
	lock *sync.Mutex,
	completeError func(error),
	_ func(),
) bool {
	node.Content = []restic.ID{}
	node.Size = uint64(em.LogicalSize)

	zeroBlobs := make(map[int64]restic.ID)
	for _, ext := range em.Extents {
		if ext.IsHole {
			// Include logical zeros in standard restic content. Store each zero
			// blob length once per file, even for multi-gigabyte holes.
			for left := ext.Length; left > 0; {
				if err := ctx.Err(); err != nil {
					completeError(err)
					return false
				}
				n := min(left, int64(chunkReadBufSize))
				id, ok := zeroBlobs[n]
				if !ok {
					buf := s.uploader.BlobBufferPool().Get()
					buf.Data = buf.Data[:n]
					clear(buf.Data)
					var uploadErr error
					done := make(chan struct{})
					s.uploader.SaveBlobAsync(ctx, restic.DataBlob, buf, restic.ID{}, false, func(newID restic.ID, known bool, stored int, err error) {
						id, uploadErr = newID, err
						if !known && err == nil {
							fnr.stats.DataBlobs++
							fnr.stats.DataSize += uint64(n)
							fnr.stats.DataSizeInRepo += uint64(stored)
						}
						close(done)
					})
					<-done
					if uploadErr != nil {
						completeError(uploadErr)
						return false
					}
					zeroBlobs[n] = id
				}
				node.Content = append(node.Content, id)
				left -= n
			}
			s.CompleteBlob(uint64(ext.Length))
			continue
		}

		var sr io.Reader = io.NewSectionReader(f, ext.LogicalOffset, ext.Length)
		var digest hash.Hash
		if s.APFSCloneCache.ShouldTrack(em.DeviceID, ext) {
			if cached, ok := s.APFSCloneCache.LookupVerified(ctx, em.DeviceID, ext.PhysicalOffset, ext.Length, io.NewSectionReader(f, ext.LogicalOffset, ext.Length)); ok {
				lock.Lock()
				node.Content = append(node.Content, cached.BlobIDs...)
				lock.Unlock()
				s.CompleteBlob(cached.Bytes)
				continue
			}
			digest = sha256.New()
			sr = io.TeeReader(sr, digest)
		}
		chnker.Reset()
		chunkState.reset()

		var extBlobs []restic.ID
		var wg sync.WaitGroup
		var extErr error
		var bytesRead int64
		var extMu sync.Mutex

		for {
			buf := s.uploader.BlobBufferPool().Get()
			chunkData, err := chunkState.readNextChunk(sr, chnker, buf.Data)
			if err == io.EOF {
				buf.Release()
				break
			}
			if err != nil {
				buf.Release()
				wg.Wait()
				completeError(err)
				return false
			}
			buf.Data = chunkData
			chunkSize := len(buf.Data)
			bytesRead += int64(chunkSize)

			if ctx.Err() != nil {
				buf.Release()
				wg.Wait()
				completeError(ctx.Err())
				return false
			}

			extMu.Lock()
			pos := len(extBlobs)
			extBlobs = append(extBlobs, restic.ID{})
			extMu.Unlock()

			wg.Add(1)
			s.uploader.SaveBlobAsync(ctx, restic.DataBlob, buf, restic.ID{}, false, func(newID restic.ID, known bool, sizeInRepo int, err error) {
				defer wg.Done()
				extMu.Lock()
				if err != nil {
					if extErr == nil {
						extErr = err
					}
					extMu.Unlock()
					return
				}
				extBlobs[pos] = newID
				extMu.Unlock()

				lock.Lock()
				if !known {
					fnr.stats.DataBlobs++
					fnr.stats.DataSize += uint64(chunkSize)
					fnr.stats.DataSizeInRepo += uint64(sizeInRepo)
				}
				lock.Unlock()
			})
			s.CompleteBlob(uint64(chunkSize))
		}

		wg.Wait()
		if extErr == nil && bytesRead != ext.Length {
			extErr = io.ErrUnexpectedEOF
		}
		if extErr != nil {
			completeError(extErr)
			return false
		}

		if digest != nil {
			var id restic.ID
			digest.Sum(id[:0])
			s.APFSCloneCache.RecordVerified(em.DeviceID, ext.PhysicalOffset, ext.Length, extBlobs, id)
		}
		lock.Lock()
		node.Content = append(node.Content, extBlobs...)
		lock.Unlock()
	}

	return true
}

func (s *fileSaver) worker(ctx context.Context, jobs <-chan saveFileJob) {
	chnker := s.chunkerFactory.NewChunker()
	chunkState := &fileChunkState{readBuf: make([]byte, chunkReadBufSize)}

	for {
		var job saveFileJob
		var ok bool
		select {
		case <-ctx.Done():
			return
		case job, ok = <-jobs:
			if !ok {
				return
			}
		}

		s.saveFile(ctx, chnker, chunkState, job.snPath, job.target, job.file, job.start, func() {
			if job.completeReading != nil {
				job.completeReading()
			}
		}, func(res futureNodeResult) {
			if job.complete != nil {
				job.complete(res.node, res.stats)
			}
			job.ch <- res
			close(job.ch)
		})
	}
}
