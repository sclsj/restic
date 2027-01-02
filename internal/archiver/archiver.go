package archiver

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/restic/restic/internal/apfs"
	"github.com/restic/restic/internal/data"
	"github.com/restic/restic/internal/debug"
	"github.com/restic/restic/internal/errors"
	"github.com/restic/restic/internal/feature"
	"github.com/restic/restic/internal/fs"
	"github.com/restic/restic/internal/fsevents"
	"github.com/restic/restic/internal/restic"
	"golang.org/x/sync/errgroup"
)

// SelectByNameFunc returns true for all items that should be included (files and
// dirs). If false is returned, files are ignored and dirs are not even walked.
type SelectByNameFunc func(item string) bool

// SelectFunc returns true for all items that should be included (files and
// dirs). If false is returned, files are ignored and dirs are not even walked.
type SelectFunc func(item string, fi *fs.ExtendedFileInfo, fs fs.FS) bool

// ErrorFunc is called when an error during archiving occurs. When nil is
// returned, the archiver continues, otherwise it aborts and passes the error
// up the call stack.
type ErrorFunc func(file string, err error) error

// ItemStats collects some statistics about a particular file or directory.
type ItemStats struct {
	DataBlobs      int    // number of new data blobs added for this item
	DataSize       uint64 // sum of the sizes of all new data blobs
	DataSizeInRepo uint64 // sum of the bytes added to the repo (including compression and crypto overhead)
	TreeBlobs      int    // number of new tree blobs added for this item
	TreeSize       uint64 // sum of the sizes of all new tree blobs
	TreeSizeInRepo uint64 // sum of the bytes added to the repo (including compression and crypto overhead)
}

type ChangeStats struct {
	New       uint
	Changed   uint
	Unchanged uint
}

type Summary struct {
	BackupStart    time.Time
	BackupEnd      time.Time
	Files, Dirs    ChangeStats
	ProcessedBytes uint64
	ItemStats
}

// Add adds other to the current ItemStats.
func (s *ItemStats) Add(other ItemStats) {
	s.DataBlobs += other.DataBlobs
	s.DataSize += other.DataSize
	s.DataSizeInRepo += other.DataSizeInRepo
	s.TreeBlobs += other.TreeBlobs
	s.TreeSize += other.TreeSize
	s.TreeSizeInRepo += other.TreeSizeInRepo
}

// toNoder returns a data.Node for a File.
type toNoder interface {
	ToNode(ignoreXattrListError bool, warnf func(format string, args ...any)) (*data.Node, error)
}

type archiverRepo interface {
	restic.Loader
	restic.WithBlobUploader
	restic.SaverUnpacked[restic.WriteableFileType]

	ChunkerFactory() restic.ChunkerFactory
}

// Archiver saves a directory structure to the repo.
//
// An Archiver has a number of worker goroutines handling saving the different
// data structures to the repository, the details are implemented by the
// fileSaver, blobSaver, and treeSaver types.
//
// The main goroutine (the one calling Snapshot()) traverses the directory tree
// and delegates all work to these worker pools. They return a futureNode which
// can be resolved later, by calling Wait() on it.
type Archiver struct {
	Repo         archiverRepo
	SelectByName SelectByNameFunc
	Select       SelectFunc
	FS           fs.FS
	Options      Options

	fileSaver *fileSaver
	treeSaver *treeSaver
	mu        sync.Mutex
	summary   *Summary
	checkpointErrors atomic.Uint64
	bootstrapFiles atomic.Uint64

	// Error is called for all errors that occur during backup.
	Error ErrorFunc

	// CompleteItem is called for all files and dirs once they have been
	// processed successfully. The parameter item contains the path as it will
	// be in the snapshot after saving. s contains some statistics about this
	// particular file/dir.
	//
	// Once reading a file has completed successfully (but not saving it yet),
	// CompleteItem will be called with a zero ItemAction.
	//
	// CompleteItem may be called asynchronously from several different
	// goroutines!
	CompleteItem func(item string, action ItemAction, s ItemStats, d time.Duration)

	// CompleteSubtree credits previously checkpointed descendants in bulk.
	CompleteSubtree func(files, dirs uint)

	// StartFile is called when a file is being processed by a worker.
	StartFile func(filename string)

	// CompleteBlob is called for all saved blobs for files.
	CompleteBlob func(bytes uint64)

	// WithAtime configures if the access time for files and directories should
	// be saved. Enabling it may result in much metadata, so it's off by
	// default.
	WithAtime bool

	// Flags controlling change detection. See doc/040_backup.rst for details.
	ChangeIgnoreFlags uint

	// for excluded items
	ExcludedItem func(path string)
}

// Flags for the ChangeIgnoreFlags bitfield.
const (
	ChangeIgnoreCtime = 1 << iota
	ChangeIgnoreInode
)

// Options is used to configure the archiver.
type Options struct {
	// Package-private research path. A selective pass cannot publish here.
	indexed *indexedPass

	// ReadConcurrency sets how many files are read in concurrently. If
	// it's set to zero, at most two files are read in concurrently (which
	// turned out to be a good default for most situations).
	ReadConcurrency uint

	// SaveTreeConcurrency sets how many trees are marshalled and saved to the
	// repo concurrently.
	SaveTreeConcurrency uint

	// APFSSparse skips unallocated APFS sparse zero holes via SEEK_DATA/SEEK_HOLE.
	APFSSparse bool

	// APFSCloneCache deduplicates shared physical APFS clonefile() extents.
	APFSCloneCache *apfs.CloneExtentCache

	// ResumeJournal checkpoints completed file nodes for resumable backups.
	ResumeJournal *ResumeJournal
	ReferenceCache *ReferenceCache

	// FSEventsDirtyIndex allows skipping clean directory subtrees during macOS incremental backups.
	FSEventsDirtyIndex *fsevents.DirtyPathIndex

	// NativeChanged vetoes parent reuse by object ID. Always visit every directory in this mode.
	NativeChanged func(inode uint64) bool
	// ReplicationOwners only vetoes reuse and collects the next baseline.
	ReplicationOwners *apfs.OwnerIndex

	// ForceReadFiles rebuilds an uncertified baseline without trusting any
	// parent file stat information, while preserving ancestry and statistics.
	ForceReadFiles bool

	// BootstrapParent trusts strict metadata for individual files only,
	// never the completeness of an old directory or its event history.
	BootstrapParent bool
	// Historical events can veto a file match, never authorize a directory skip.
	BootstrapInvalidations *fsevents.DirtyPathIndex
}

// applyDefaults returns a copy of o with the default options set for all unset
// fields.
func (o Options) applyDefaults() Options {
	if o.ReadConcurrency == 0 {
		// two is a sweet spot for almost all situations. We've done some
		// experiments documented here:
		// https://github.com/borgbackup/borg/issues/3500
		o.ReadConcurrency = 2
	}

	if o.SaveTreeConcurrency == 0 {
		// can either wait for a file, wait for a tree, serialize a tree or wait for saveblob
		// the last two are cpu-bound and thus mutually exclusive.
		// Also allow waiting for ReadConcurrency files, this is the maximum of files
		// which currently can be in progress. The main backup loop blocks when trying to queue
		// more files to read.
		o.SaveTreeConcurrency = uint(runtime.GOMAXPROCS(0)) + o.ReadConcurrency
	}

	return o
}

// New initializes a new archiver.
func New(repo archiverRepo, filesystem fs.FS, opts Options) *Archiver {
	arch := &Archiver{
		Repo:         repo,
		SelectByName: func(_ string) bool { return true },
		Select:       func(_ string, _ *fs.ExtendedFileInfo, _ fs.FS) bool { return true },
		FS:           filesystem,
		Options:      opts.applyDefaults(),

		CompleteItem: func(string, ItemAction, ItemStats, time.Duration) {},
		StartFile:    func(string) {},
		CompleteBlob: func(uint64) {},
		ExcludedItem: func(string) {},
	}

	return arch
}

// error calls arch.Error if it is set and the error is different from context.Canceled.
func (arch *Archiver) error(item string, err error) error {
	if err != nil {
		arch.checkpointErrors.Add(1)
	}
	if arch.Error == nil || err == nil {
		return err
	}

	if err == context.Canceled {
		return err
	}

	// not all errors include the filepath, thus add it if it is missing
	// errors include quoted file path, so we need to quote it too
	if !strings.Contains(err.Error(), item) && !strings.Contains(err.Error(), strconv.Quote(item)) {
		err = fmt.Errorf("%q: %w", item, err)
	}

	errf := arch.Error(item, err)
	if err != errf {
		debug.Log("item %v: error was filtered by handler, before: %q, after: %v", item, err, errf)
	}
	return errf
}

func (arch *Archiver) trackItem(item string, previous, current *data.Node, s ItemStats, d time.Duration) {
	action := itemProgressAction(previous, current)
	arch.CompleteItem(item, action, s, d)

	arch.mu.Lock()
	defer arch.mu.Unlock()

	arch.summary.ItemStats.Add(s)

	if action.IsZero() {
		// last item or an error occurred
		return
	}

	arch.summary.ProcessedBytes += current.Size

	switch action {
	case ActionDirNew:
		arch.summary.Dirs.New++
	case ActionDirUnchanged:
		arch.summary.Dirs.Unchanged++
	case ActionDirModified:
		arch.summary.Dirs.Changed++

	case ActionFileNew:
		arch.summary.Files.New++
	case ActionFileUnchanged:
		arch.summary.Files.Unchanged++
	case ActionFileModified:
		arch.summary.Files.Changed++
	}
}

// accountSkippedSubtree credits validated unchanged repository content.
func (arch *Archiver) accountSkippedSubtree(ctx context.Context, treeID restic.ID) bool {
	s,ok:=arch.inspectSkippedSubtree(ctx,treeID)
	if !ok{return false}
	arch.mu.Lock()
	arch.summary.Files.Unchanged += s.Files
	arch.summary.Dirs.Unchanged += s.Dirs
	arch.summary.ProcessedBytes += s.Bytes
	arch.mu.Unlock()
	arch.CompleteBlob(s.Bytes)
	if arch.CompleteSubtree != nil {
		arch.CompleteSubtree(s.Files, s.Dirs)
	}
	return true
}

// nodeFromFileInfo returns the restic node from an os.FileInfo.
func (arch *Archiver) nodeFromFileInfo(snPath, filename string, meta toNoder, ignoreXattrListError bool) (*data.Node, error) {
	node, err := meta.ToNode(ignoreXattrListError, func(format string, args ...any) {
		_ = arch.error(filename, fmt.Errorf(format, args...))
	})
	// node does not exist. This prevents all further processing for this file.
	// If an error and a node are returned, then preserve as much data as possible (see below).
	if err != nil && node == nil {
		return nil, err
	}
	if !arch.WithAtime {
		node.AccessTime = node.ModTime
	}
	// Snapshot mount st_dev is ephemeral. Normalize only archive metadata,
	// never the source descriptor identity used for access/extent validation.
	if source,ok:=meta.(interface{ArchiveDeviceID() uint64});ok {
		if dev:=source.ArchiveDeviceID();dev!=0 {node.DeviceID=dev}
	}
	if feature.Flag.Enabled(feature.DeviceIDForHardlinks) {
		if node.Links == 1 || node.Type == data.NodeTypeDir {
			// the DeviceID is only necessary for hardlinked files
			// when using subvolumes or snapshots their deviceIDs tend to change which causes
			// restic to upload new tree blobs
			node.DeviceID = 0
		}
	}
	// overwrite name to match that within the snapshot
	node.Name = path.Base(snPath)
	// do not filter error for nodes of irregular or invalid type
	if node.Type != data.NodeTypeIrregular && node.Type != data.NodeTypeInvalid && err != nil {
		err = fmt.Errorf("incomplete metadata for %q: %w", filename, err)
		return node, arch.error(filename, err)
	}
	return node, err
}

// loadSubtree tries to load the subtree referenced by node. In case of an error, nil is returned.
// If there is no node to load, then nil is returned without an error.
func (arch *Archiver) loadSubtree(ctx context.Context, node *data.Node) (data.TreeNodeIterator, error) {
	if node == nil || node.Type != data.NodeTypeDir || node.Subtree == nil {
		return nil, nil
	}

	tree, err := data.LoadTree(ctx, arch.Repo, *node.Subtree)
	if err != nil {
		debug.Log("unable to load tree %v: %v", node.Subtree.Str(), err)
		// a tree in the repository is not readable -> warn the user
		return nil, arch.wrapLoadTreeError(*node.Subtree, err)
	}

	return tree, nil
}

func (arch *Archiver) wrapLoadTreeError(id restic.ID, err error) error {
	if _, ok := arch.Repo.LookupBlobSize(restic.BlobHandle{Type: restic.TreeBlob, ID: id}); ok {
		err = errors.Errorf("tree %v could not be loaded; the repository could be damaged: %v", id, err)
	} else {
		err = errors.Errorf("tree %v is not known; the repository could be damaged, run `repair index` to try to repair it", id)
	}
	return err
}

// saveDir stores a directory in the repo and returns the node. snPath is the
// path within the current snapshot.
func (arch *Archiver) saveDir(ctx context.Context, snPath string, dir string, meta fs.File, previous data.TreeNodeIterator, complete fileCompleteFunc) (d futureNode, err error) {
	debug.Log("%v %v", snPath, dir)

	// An ignored source error invalidates every containing directory, but
	// must not disable consolidation for the rest of a long backup.
	startErrors := arch.checkpointErrors.Load()
	treeNode, names, err := arch.dirToNodeAndEntries(snPath, dir, meta)
	if err != nil {
		return futureNode{}, err
	}

	if p := arch.Options.indexed; p != nil && p.policy != nil {
		if err := p.checkMarkers(arch.FS, snPath, dir); err != nil {
			return futureNode{}, err
		}
	}
	nodes := make([]futureNode, 0, len(names))

	finder := data.NewTreeFinder(previous)
	defer finder.Close()

	var lastExcluded string

	for _, name := range names {
		// test if context has been cancelled
		if ctx.Err() != nil {
			debug.Log("context has been cancelled, aborting")
			return futureNode{}, ctx.Err()
		}

		if name == lastExcluded {
			// Skip duplicate directory entry if it was already excluded.
			// This avoids printing errors about duplicate directory entries even though the entry in question is ignored.
			continue
		}

		pathname := arch.FS.Join(dir, name)
		oldNode, err := finder.Find(name)
		err = arch.error(pathname, err)
		if err != nil {
			return futureNode{}, err
		}
		snItem := join(snPath, name)
		fn, excluded, err := arch.save(ctx, snItem, pathname, oldNode, false)

		// return error early if possible
		if err != nil {
			err = arch.error(pathname, err)
			if err == nil {
				// ignore error
				continue
			}

			return futureNode{}, err
		}

		if excluded {
			lastExcluded = name
			continue
		}

		nodes = append(nodes, fn)
	}

	var cp *directoryBuilder
	if arch.Options.ResumeJournal.HasDirectoryCheckpoints() && arch.checkpointErrors.Load() == startErrors {
		fi, statErr := meta.Stat()
		source, absErr := arch.FS.Abs(dir)
		if statErr == nil && absErr == nil && fi.Inode == treeNode.Inode && len(nodes) <= maxDirectoryRefs {
			if d := arch.Options.ResumeJournal.boundStore(fi.DeviceID); d != nil {
				cp = &directoryBuilder{d: d, repo: arch.Repo, path: snPath, source: source, inode: fi.Inode, errors: &arch.checkpointErrors, startErrors: startErrors}
			}
		}
	}
	fn := arch.treeSaver.saveWithCheckpoint(ctx, snPath, dir, treeNode, nodes, complete, cp)

	return fn, nil
}

func (arch *Archiver) dirToNodeAndEntries(snPath, dir string, meta fs.File) (node *data.Node, names []string, err error) {
	err = meta.MakeReadable()
	if err != nil {
		return nil, nil, fmt.Errorf("openfile for readdirnames failed: %w", err)
	}

	node, err = arch.nodeFromFileInfo(snPath, dir, meta, false)
	if err != nil {
		return nil, nil, err
	}
	if node.Type != data.NodeTypeDir {
		return nil, nil, fmt.Errorf("directory %q changed type, refusing to archive", snPath)
	}

	names, err = meta.Readdirnames(-1)
	if err != nil {
		return nil, nil, fmt.Errorf("readdirnames %q failed: %w", dir, err)
	}
	sort.Strings(names)

	return node, names, nil
}

// futureNode holds a reference to a channel that returns a FutureNodeResult
// or a reference to an already existing result. If the result is available
// immediately, then storing a reference directly requires less memory than
// using the indirection via a channel.
type futureNode struct {
	ch  <-chan futureNodeResult
	res *futureNodeResult
}

type futureNodeResult struct {
	snPath, target string

	node  *data.Node
	stats ItemStats
	err   error
}

func newFutureNode() (futureNode, chan<- futureNodeResult) {
	ch := make(chan futureNodeResult, 1)
	return futureNode{ch: ch}, ch
}

func newFutureNodeWithResult(res futureNodeResult) futureNode {
	return futureNode{
		res: &res,
	}
}

func (fn *futureNode) take(ctx context.Context) futureNodeResult {
	if fn.res != nil {
		res := fn.res
		// free result
		fn.res = nil
		return *res
	}
	select {
	case res, ok := <-fn.ch:
		if ok {
			// free channel
			fn.ch = nil
			return res
		}
	case <-ctx.Done():
		return futureNodeResult{err: ctx.Err()}
	}
	// A closed channel may race with cancellation; preserve the context error
	// when it is already available. A missing result without cancellation is
	// still a hard failure, never an excluded or successful node.
	if err:=ctx.Err();err!=nil{return futureNodeResult{err:err}}
	return futureNodeResult{err: errors.Errorf("no result")}
}

// allBlobsPresent checks if all blobs (contents) of the given node are
// present in the index.
func (arch *Archiver) allBlobsPresent(previous *data.Node) bool {
	if raw,ok:=previous.GenericAttributes[data.TypeDarwinSparseExtents];ok {
		_,err:=apfs.LegacySparseLayout(raw,previous.Size,previous.Content,arch.Repo.LookupBlobSize)
		return err==nil
	}
	var total uint64
	for _, id := range previous.Content {
		n, ok := arch.Repo.LookupBlobSize(restic.BlobHandle{Type: restic.DataBlob, ID: id})
		if !ok || uint64(n)>previous.Size-total {return false}
		total+=uint64(n)
	}
	return total==previous.Size
}

// save saves a target (file or directory) to the repo. If the item is
// excluded, this function returns a nil node and error, with excluded set to
// true.
//
// Errors and completion needs to be handled by the caller.
//
// snPath is the path within the current snapshot.
//
// explicit is true when this path was a backup target (tree leaf with Explicit
// set); Excludes (`SelectByName` and `Select`) are skipped for that path only.
func (arch *Archiver) save(ctx context.Context, snPath, target string, previous *data.Node, explicit bool) (fn futureNode, excluded bool, err error) {
	start := time.Now()

	debug.Log("%v target %q, previous %v", snPath, target, previous)
	abstarget, err := arch.FS.Abs(target)
	if err != nil {
		return futureNode{}, false, err
	}

	filterError := func(err error) (futureNode, bool, error) {
		err = arch.error(abstarget, err)
		if err != nil {
			return futureNode{}, false, errors.WithStack(err)
		}
		return futureNode{}, true, nil
	}
	filterNotExist := func(err error) error {
		if errors.Is(err, os.ErrNotExist) {
			arch.checkpointErrors.Add(1)
			return nil
		}
		return err
	}
	// exclude files by path before running Lstat to reduce number of lstat calls
	if !explicit && !arch.SelectByName(abstarget) {
		if p := arch.Options.indexed; p != nil && p.policy != nil && p.policy.Static(abstarget) {
			return futureNode{}, true, p.watchExcluded(snPath)
		}
		debug.Log("%v is excluded by path", target)
		arch.ExcludedItem(abstarget)
		return futureNode{}, true, nil
	}

	if p := arch.Options.indexed; p != nil && !explicit && p.reuse(snPath, previous) {
		if p.policy != nil {
			// The replication plan covers the source. Independently check
			// repository availability exactly as for other subtree skips.
			switch previous.Type {
			case data.NodeTypeDir:
				if previous.Subtree == nil || !arch.accountSkippedSubtree(ctx, *previous.Subtree) {
					return futureNode{}, false, fmt.Errorf("cannot certify repository subtree %q", snPath)
				}
			case data.NodeTypeFile:
				if !arch.allBlobsPresent(previous) {
					return futureNode{}, false, fmt.Errorf("cannot certify repository file %q", snPath)
				}
				arch.CompleteBlob(previous.Size)
			}
			if previous.Type == data.NodeTypeFile || previous.Type == data.NodeTypeDir {
				arch.trackItem(snPath, previous, previous, ItemStats{}, time.Since(start))
			}
		}
		return newFutureNodeWithResult(futureNodeResult{snPath: snPath, target: target, node: previous}), false, nil
	}

	meta, err := arch.FS.OpenFile(target, fs.O_NOFOLLOW, true)
	if err != nil {
		debug.Log("open metadata for %v returned error: %v", target, err)
		// ignore if file disappeared since it was returned by readdir
		return filterError(filterNotExist(err))
	}
	closeFile := true
	defer func() {
		if closeFile {
			cerr := meta.Close()
			if err == nil {
				err = cerr
			}
		}
	}()

	// get file info and run remaining select functions that require file information
	fi, err := meta.Stat()
	if err != nil {
		debug.Log("lstat() for %v returned error: %v", target, err)
		// ignore if file disappeared since it was returned by readdir
		return filterError(filterNotExist(err))
	}
	if !explicit && !arch.Select(abstarget, fi, arch.FS) {
		if p := arch.Options.indexed; p != nil && p.policy != nil && !p.blockedDirs[path.Dir(snPath)] {
			return futureNode{}, true, p.watchExcluded(snPath)
		}
		debug.Log("%v is excluded", target)
		arch.ExcludedItem(abstarget)
		return futureNode{}, true, nil
	}

	if p := arch.Options.indexed; p != nil {
		refresh := !explicit && p.refreshCandidate(snPath, previous, fi, meta)
		if err := p.observe(snPath, fi, meta); err != nil {
			return futureNode{}, false, err
		}
		if refresh && arch.allBlobsPresent(previous) {
			node, err := arch.nodeFromFileInfo(snPath, target, meta, false)
			if err != nil {
				return futureNode{}, false, err
			}
			if plainWatch(node) {
				node.Content = previous.Content
				if node.Equals(*previous) {
					if p.marked[snPath] {
						p.accessReused++
						p.accessBytes += node.Size
					} else {
						p.watchReused++
						p.watchBytes += node.Size
					}
					arch.CompleteBlob(node.Size)
					arch.trackItem(snPath, previous, node, ItemStats{}, time.Since(start))
					return newFutureNodeWithResult(futureNodeResult{snPath: snPath, target: target, node: node}), false, nil
				}
			}
		}
		if fi.Mode.IsDir() && previous != nil && previous.Inode != fi.Inode {
			previous = nil
		}
	}

	switch {
	case fi.Mode.IsRegular():
		debug.Log("  %v regular file", target)

		// check if the file has not changed before performing a fopen operation (more expensive, specially
		// in network filesystems)
		// A recorded mutation overrides stat equality. Hardlink changes may
		// arrive under an alias, so do not trust metadata for linked files
		// in an event-accelerated traversal.
		index := arch.Options.FSEventsDirtyIndex
		reuse := previous != nil && !arch.Options.ForceReadFiles
		if owners := arch.Options.ReplicationOwners; owners != nil {
			if owners.Observe(meta, snPath, fi.Inode, uint64(fi.Links)) {
				reuse = false
			}
		}
		if reuse && (arch.Options.NativeChanged != nil || arch.Options.ReplicationOwners != nil || arch.Options.BootstrapParent) {
			reuse = index == nil && canReuseParentFile(fi, previous, arch.ChangeIgnoreFlags)
			if changed := arch.Options.NativeChanged; reuse && changed != nil {
				reuse = !changed(fi.Inode)
			}
			if veto := arch.Options.BootstrapInvalidations; reuse && arch.Options.BootstrapParent && veto != nil {
				reuse = shouldSkipDirCanonical(veto, abstarget)
			}
		} else if reuse {
			reuse = !fileChanged(fi, previous, arch.ChangeIgnoreFlags) && (index == nil || (fi.Links == 1 && shouldSkipDirCanonical(index, abstarget)))
		}
		if reuse && !vetoParentReuse(meta, fi.Inode) {
			if arch.allBlobsPresent(previous) {
				if arch.Options.BootstrapParent {
					arch.bootstrapFiles.Add(1)
				}
				debug.Log("%v hasn't changed, using old list of blobs", target)
				arch.trackItem(snPath, previous, previous, ItemStats{}, time.Since(start))
				arch.CompleteBlob(previous.Size)
				node, err := arch.nodeFromFileInfo(snPath, target, meta, false)
				if err != nil {
					return futureNode{}, false, err
				}

				// copy list of blobs and preserve APFS sparse extent metadata for unchanged files
				node.Content = previous.Content
				for _, attr := range []data.GenericAttributeType{data.TypeDarwinSparseExtents, data.TypeDarwinSparse} {
					rawSparse, ok := previous.GenericAttributes[attr]
					if !ok {
						continue
					}
					if node.GenericAttributes == nil {
						node.GenericAttributes = make(map[data.GenericAttributeType]json.RawMessage)
					}
					node.GenericAttributes[attr] = rawSparse
				}

				fn = newFutureNodeWithResult(futureNodeResult{
					snPath: snPath,
					target: target,
					node:   node,
				})
				return fn, false, nil
			}

			debug.Log("%v hasn't changed, but contents are missing!", target)
			// There are contents missing - inform user!
			err := errors.Errorf("parts of %q not found in the repository index; storing the file again", target)
			err = arch.error(abstarget, err)
			if err != nil {
				return futureNode{}, false, err
			}
		}

		// reopen file and do an fstat() on the open file to check it is still
		// a file (and has not been exchanged for e.g. a symlink)
		err := meta.MakeReadable()
		if err != nil {
			debug.Log("MakeReadable() for %v returned error: %v", target, err)
			return filterError(err)
		}

		fi, err := meta.Stat()
		if err != nil {
			debug.Log("stat() on opened file %v returned error: %v", target, err)
			return filterError(err)
		}

		// make sure it's still a file
		if !fi.Mode.IsRegular() {
			err = errors.Errorf("file %q changed type, refusing to archive", target)
			return filterError(err)
		}

		if p := arch.Options.indexed; p != nil && p.parent != nil && p.ranges != nil {
			meta = p.ranges.wrap(arch, target, meta, previous, fi)
		}
		closeFile = false

		// Save will close the file, we don't need to do that
		fn = arch.fileSaver.Save(ctx, snPath, target, meta, func() {
			arch.StartFile(snPath)
		}, func() {
			arch.trackItem(snPath, nil, nil, ItemStats{}, 0)
		}, func(node *data.Node, stats ItemStats) {
			arch.trackItem(snPath, previous, node, stats, time.Since(start))
		})

	case fi.Mode.IsDir():
		debug.Log("  %v dir", target)

		snItem := snPath + "/"

		// Only real, selected directories on the currently verified mount
		// reach here. Structural ancestors never go through this shortcut.
		if d := arch.Options.ResumeJournal.boundStore(fi.DeviceID); d != nil {
			if index, ok := arch.Repo.(persistedIndex); ok {
				if s, valid := d.reusableWithCache(ctx, index, snPath, abstarget, fi.Inode, arch.Options.ReferenceCache); valid {
					node, err := arch.nodeFromFileInfo(snPath, target, meta, false)
					if err != nil {
						return futureNode{}, false, err
					}
					node.Subtree = &s.Tree
					arch.mu.Lock()
					arch.summary.Files.Unchanged += s.Files
					arch.summary.Dirs.Unchanged += s.Dirs
					arch.summary.ProcessedBytes += s.Bytes
					arch.mu.Unlock()
					arch.CompleteBlob(s.Bytes)
					if arch.CompleteSubtree != nil {
						arch.CompleteSubtree(s.Files, s.Dirs)
					}
					arch.trackItem(snItem, previous, node, ItemStats{}, time.Since(start))
					return newFutureNodeWithResult(futureNodeResult{snPath: snPath, target: target, node: node}), false, nil
				}
			}
		}

		// macOS FSEvents fast-path: if no FSEvents mutations occurred inside this directory
		// subtree since the parent snapshot's cursor and the previous tree blob exists in the
		// repo index, reuse previous.Subtree directly without reading or descending on disk.
		if arch.Options.NativeChanged == nil && arch.Options.ReplicationOwners == nil && !arch.Options.BootstrapParent && !arch.Options.ForceReadFiles && arch.Options.FSEventsDirtyIndex != nil &&
			previous != nil && previous.Type == data.NodeTypeDir && previous.Subtree != nil &&
			shouldSkipDirCanonical(arch.Options.FSEventsDirtyIndex, abstarget) {
			if _, ok := arch.Repo.LookupBlobSize(restic.BlobHandle{Type: restic.TreeBlob, ID: *previous.Subtree}); ok && arch.accountSkippedSubtree(ctx, *previous.Subtree) {
				debug.Log("fsevents: skipping clean directory subtree %q (reusing tree %v)", snPath, previous.Subtree.Str())
				node, err := arch.nodeFromFileInfo(snPath, target, meta, false)
				if err != nil {
					return futureNode{}, false, err
				}
				subtreeID := *previous.Subtree
				node.Subtree = &subtreeID
				arch.trackItem(snItem, previous, node, ItemStats{}, time.Since(start))
				fn = newFutureNodeWithResult(futureNodeResult{
					snPath: snPath,
					target: target,
					node:   node,
				})
				return fn, false, nil
			}
		}

		oldSubtree, err := arch.loadSubtree(ctx, previous)
		if err != nil {
			err = arch.error(abstarget, err)
		}
		if err != nil {
			return futureNode{}, false, err
		}

		fn, err = arch.saveDir(ctx, snPath, target, meta, oldSubtree,
			func(node *data.Node, stats ItemStats) {
				arch.trackItem(snItem, previous, node, stats, time.Since(start))
			})
		if err != nil {
			debug.Log("SaveDir for %v returned error: %v", snPath, err)
			return futureNode{}, false, err
		}

	case fi.Mode&os.ModeSocket > 0:
		debug.Log("  %v is a socket, ignoring", target)
		return futureNode{}, true, nil

	default:
		debug.Log("  %v other", target)

		node, err := arch.nodeFromFileInfo(snPath, target, meta, false)
		if err != nil {
			return futureNode{}, false, err
		}
		fn = newFutureNodeWithResult(futureNodeResult{
			snPath: snPath,
			target: target,
			node:   node,
		})
	}

	debug.Log("return after %.3f", time.Since(start).Seconds())

	return fn, false, nil
}

// shouldSkipDirCanonical checks both abstarget and its symlink-resolved canonical path
// against DirtyPathIndex so relative targets or symlinked parent directories never miss
// FSEvents mutations reported under the real canonical path.
func shouldSkipDirCanonical(idx *fsevents.DirtyPathIndex, abstarget string) bool {
	if !idx.ShouldSkipDir(abstarget) {
		return false
	}
	realPath, err := filepath.EvalSymlinks(abstarget)
	if err != nil || realPath == "" {
		return false
	}
	return idx.ShouldSkipDir(realPath)
}

func (arch *Archiver) BootstrapFiles() uint64 { return arch.bootstrapFiles.Load() }

// A snapshot may veto a metadata match. It cannot override an existing reason to read.
func vetoParentReuse(file fs.File, inode uint64) bool {
	guard, ok := file.(interface{ VetoParentReuse(uint64) bool })
	return ok && guard.VetoParentReuse(inode)
}

func canReuseParentFile(fi *fs.ExtendedFileInfo, previous *data.Node, ignore uint) bool {
	return ignore == 0 && previous != nil && previous.Error == "" && fi.Links == 1 && previous.Links == 1 &&
		fi.Inode != 0 && !fi.ChangeTime.IsZero() && !fi.ModTime.IsZero() && !fileChanged(fi, previous, 0)
}

// fileChanged tries to detect whether a file's content has changed compared
// to the contents of node, which describes the same path in the parent backup.
// It should only be run for regular files.
func fileChanged(fi *fs.ExtendedFileInfo, node *data.Node, ignoreFlags uint) bool {
	switch {
	case node == nil:
		return true
	case node.Type != data.NodeTypeFile:
		// We're only called for regular files, so this is a type change.
		return true
	case uint64(fi.Size) != node.Size:
		return true
	case !fi.ModTime.Equal(node.ModTime):
		return true
	}

	checkCtime := ignoreFlags&ChangeIgnoreCtime == 0
	checkInode := ignoreFlags&ChangeIgnoreInode == 0

	switch {
	case checkCtime && !fi.ChangeTime.Equal(node.ChangeTime):
		return true
	case checkInode && node.Inode != fi.Inode:
		return true
	}

	return false
}

// join returns all elements separated with a forward slash.
func join(elem ...string) string {
	return path.Join(elem...)
}

// saveTree stores a Tree in the repo, returned is the tree. snPath is the path
// within the current snapshot.
func (arch *Archiver) saveTree(ctx context.Context, snPath string, atree *tree, previous data.TreeNodeIterator, complete fileCompleteFunc) (futureNode, int, error) {

	var node *data.Node
	if snPath != "/" {
		if atree.FileInfoPath == "" {
			return futureNode{}, 0, errors.Errorf("FileInfoPath for %q is empty", snPath)
		}

		var err error
		node, err = arch.dirPathToNode(snPath, atree.FileInfoPath)
		if err != nil {
			return futureNode{}, 0, err
		}
	} else {
		// fake root node
		node = &data.Node{}
	}

	debug.Log("%v (%v nodes)", snPath, len(atree.Nodes))
	nodeNames := atree.NodeNames()
	nodes := make([]futureNode, 0, len(nodeNames))

	finder := data.NewTreeFinder(previous)
	defer finder.Close()

	// iterate over the nodes of atree in lexicographic (=deterministic) order
	for _, name := range nodeNames {
		subatree := atree.Nodes[name]

		// test if context has been cancelled
		if ctx.Err() != nil {
			return futureNode{}, 0, ctx.Err()
		}

		// this is a leaf node
		if subatree.Leaf() {
			pathname := join(snPath, name)
			oldNode, err := finder.Find(name)
			err = arch.error(pathname, err)
			if err != nil {
				return futureNode{}, 0, err
			}
			fn, excluded, err := arch.save(ctx, pathname, subatree.Path, oldNode, subatree.Explicit)

			if err != nil {
				err = arch.error(subatree.Path, err)
				if err == nil {
					// ignore error
					continue
				}
				return futureNode{}, 0, err
			}

			if !excluded {
				nodes = append(nodes, fn)
			}
			continue
		}

		snItem := join(snPath, name) + "/"
		start := time.Now()

		oldNode, err := finder.Find(name)
		err = arch.error(snItem, err)
		if err != nil {
			return futureNode{}, 0, err
		}
		oldSubtree, err := arch.loadSubtree(ctx, oldNode)
		if err != nil {
			err = arch.error(join(snPath, name), err)
		}
		if err != nil {
			return futureNode{}, 0, err
		}

		// not a leaf node, archive subtree
		fn, _, err := arch.saveTree(ctx, join(snPath, name), &subatree, oldSubtree, func(n *data.Node, is ItemStats) {
			arch.trackItem(snItem, oldNode, n, is, time.Since(start))
		})
		if err != nil {
			err = arch.error(join(snPath, name), err)
			if err == nil {
				// ignore error
				continue
			}
			return futureNode{}, 0, err
		}

		nodes = append(nodes, fn)
	}

	fn := arch.treeSaver.Save(ctx, snPath, atree.FileInfoPath, node, nodes, complete)
	return fn, len(nodes), nil
}

func (arch *Archiver) dirPathToNode(snPath, target string) (node *data.Node, err error) {
	// An absolute target can have structural ancestors outside its source
	// volume (e.g. /System/Volumes or /Volumes). These are archive containers,
	// not selected source directories. Never read their live metadata.
	if source, ok := arch.FS.(interface{ ArchiveOnlyAncestor(string) bool }); ok && source.ArchiveOnlyAncestor(target) {
		return &data.Node{Name:path.Base(snPath), Type:data.NodeTypeDir, Mode:os.ModeDir|0700}, nil
	}
	meta, err := arch.FS.OpenFile(target, 0, true)
	if err != nil {
		return nil, err
	}
	defer func() {
		cerr := meta.Close()
		if err == nil {
			err = cerr
		}
	}()

	debug.Log("%v, reading dir node data from %v", snPath, target)
	// in some cases reading xattrs for directories above the backup source is not allowed
	// thus ignore errors for such folders.
	node, err = arch.nodeFromFileInfo(snPath, target, meta, true)
	if err != nil {
		return nil, err
	}
	if node.Type != data.NodeTypeDir {
		return nil, errors.Errorf("path is not a directory: %q", target)
	}
	// Only structural ancestors pass through dirPathToNode. Applying their ACLs or protected flags (such as SF_NOUNLINK on a macOS temp parent) to restore containers can make an otherwise ordinary subtree impossible to restore.
	delete(node.GenericAttributes, data.TypeDarwinFileMetadata)
	return node, err
}

// resolveRelativeTargets replaces targets that only contain relative
// directories ("." or "../../") with the contents of the directory. Each
// element of target is processed with fs.Clean().
//
// Paths returned with Explicit true are those the user listed literally; paths
// inserted from directory expansion have Explicit false.
func resolveRelativeTargets(filesys fs.FS, targets []string) ([]backupTarget, error) {
	debug.Log("targets before resolving: %v", targets)
	result := make([]backupTarget, 0, len(targets))
	for _, target := range targets {
		if target != "" && filesys.VolumeName(target) == target {
			// special case to allow users to also specify a volume name "C:" instead of a path "C:\"
			target = target + filesys.Separator()
		} else {
			target = filesys.Clean(target)
		}
		pc, _ := pathComponents(filesys, target, false)
		if len(pc) > 0 {
			result = append(result, backupTarget{Path: target, Explicit: true})
			continue
		}

		debug.Log("replacing %q with readdir(%q)", target, target)
		entries, err := fs.Readdirnames(filesys, target, fs.O_NOFOLLOW)
		if err != nil {
			return nil, err
		}
		sort.Strings(entries)

		for _, name := range entries {
			result = append(result, backupTarget{
				Path:     filesys.Join(target, name),
				Explicit: false,
			})
		}
	}

	debug.Log("targets after resolving: %v", result)
	return result, nil
}

// SnapshotOptions collect attributes for a new snapshot.
type SnapshotOptions struct {
	Tags           data.TagList
	Hostname       string
	Excludes       []string
	BackupStart    time.Time
	Time           time.Time
	ParentSnapshot *data.Snapshot
	ProgramVersion string
	// SkipIfUnchanged omits the snapshot creation if it is identical to the parent snapshot.
	SkipIfUnchanged bool
	// ValidateSource checks the immutable source after all reads and before
	// either publication or a successful unchanged result.
	ValidateSource func(context.Context) error
}

// loadParentTree loads a tree referenced by snapshot id. If id is null, nil is returned.
func (arch *Archiver) loadParentTree(ctx context.Context, sn *data.Snapshot) data.TreeNodeIterator {
	if sn == nil {
		return nil
	}

	if sn.Tree == nil {
		debug.Log("snapshot %v has empty tree", *sn.ID())
		return nil
	}

	debug.Log("load parent tree %v", *sn.Tree)
	tree, err := data.LoadTree(ctx, arch.Repo, *sn.Tree)
	if err != nil {
		debug.Log("unable to load tree %v: %v", *sn.Tree, err)
		_ = arch.error("/", arch.wrapLoadTreeError(*sn.Tree, err))
		return nil
	}
	return tree
}

// runWorkers starts the worker pools, which are stopped when the context is cancelled.
func (arch *Archiver) runWorkers(ctx context.Context, wg *errgroup.Group, uploader restic.BlobSaverAsync) {
	arch.fileSaver = newFileSaver(ctx, wg,
		uploader,
		arch.Repo.ChunkerFactory(),
		arch.Options.ReadConcurrency)
	arch.fileSaver.CompleteBlob = arch.CompleteBlob
	arch.fileSaver.NodeFromFileInfo = arch.nodeFromFileInfo
	arch.fileSaver.APFSSparse = arch.Options.APFSSparse
	arch.fileSaver.APFSCloneCache = arch.Options.APFSCloneCache
	arch.fileSaver.ResumeJournal = arch.Options.ResumeJournal
	arch.fileSaver.Abs = arch.FS.Abs
	arch.fileSaver.VerifyNodeContent = arch.allBlobsPresent

	arch.treeSaver = newTreeSaver(ctx, wg, arch.Options.SaveTreeConcurrency, uploader, arch.error)
}

func (arch *Archiver) stopWorkers() {
	arch.fileSaver.TriggerShutdown()
	arch.treeSaver.TriggerShutdown()
	arch.fileSaver = nil
	arch.treeSaver = nil
}

// Snapshot saves several targets and returns a snapshot.
func (arch *Archiver) Snapshot(ctx context.Context, targets []string, opts SnapshotOptions) (*data.Snapshot, restic.ID, *Summary, error) {
	if p := arch.Options.indexed; p != nil {
		if err := p.begin(arch.Options, targets, opts); err != nil {
			return nil, restic.ID{}, nil, err
		}
		if err := p.checkIndexedPlan(ctx); err != nil {
			return nil, restic.ID{}, nil, err
		}
	}
	arch.checkpointErrors.Store(0)
	arch.summary = &Summary{
		BackupStart: opts.BackupStart,
	}

	cleanTargets, err := resolveRelativeTargets(arch.FS, targets)
	if err != nil {
		return nil, restic.ID{}, nil, err
	}

	atree, err := newTree(arch.FS, cleanTargets)
	if err != nil {
		return nil, restic.ID{}, nil, err
	}

	var rootTreeID restic.ID

	err = arch.Repo.WithBlobUploader(ctx, func(ctx context.Context, uploader restic.BlobSaverWithAsync) error {
		wg, wgCtx := errgroup.WithContext(ctx)
		start := time.Now()

		wg.Go(func() error {
			arch.runWorkers(wgCtx, wg, uploader)

			debug.Log("starting snapshot")
			fn, nodeCount, err := arch.saveTree(wgCtx, "/", atree, arch.loadParentTree(wgCtx, opts.ParentSnapshot), func(_ *data.Node, is ItemStats) {
				arch.trackItem("/", nil, nil, is, time.Since(start))
			})
			if err != nil {
				return err
			}

			fnr := fn.take(wgCtx)
			if fnr.err != nil {
				return fnr.err
			}

			if wgCtx.Err() != nil {
				return wgCtx.Err()
			}

			if nodeCount == 0 {
				return errors.New("snapshot is empty")
			}

			rootTreeID = *fnr.node.Subtree
			arch.stopWorkers()
			return nil
		})

		err = wg.Wait()
		debug.Log("err is %v", err)

		if err != nil {
			debug.Log("error while saving tree: %v", err)
			return err
		}
		return nil
	})
	if err != nil {
		return nil, restic.ID{}, nil, err
	}

	if j := arch.Options.ResumeJournal; j.HasDirectoryCheckpoints() {
		if err := j.directories.sync(); err != nil {
			return nil, restic.ID{}, nil, fmt.Errorf("commit directory checkpoints: %w", err)
		}
	}

	if opts.ValidateSource != nil {
		if err := opts.ValidateSource(ctx); err != nil {
			return nil, restic.ID{}, nil, fmt.Errorf("source validation before publication: %w", err)
		}
	}

	if opts.ParentSnapshot != nil && opts.SkipIfUnchanged {
		ps := opts.ParentSnapshot
		if ps.Tree != nil && rootTreeID.Equal(*ps.Tree) {
			arch.summary.BackupEnd = time.Now()
			return nil, restic.ID{}, arch.summary, nil
		}
	}

	sn, err := data.NewSnapshot(targets, opts.Tags, opts.Hostname, opts.Time)
	if err != nil {
		return nil, restic.ID{}, nil, err
	}

	sn.ProgramVersion = opts.ProgramVersion
	sn.Excludes = opts.Excludes
	if opts.ParentSnapshot != nil {
		sn.Parent = opts.ParentSnapshot.ID()
	}
	sn.Tree = &rootTreeID
	arch.summary.BackupEnd = time.Now()
	sn.Summary = &data.SnapshotSummary{
		BackupStart: arch.summary.BackupStart,
		BackupEnd:   arch.summary.BackupEnd,

		FilesNew:            arch.summary.Files.New,
		FilesChanged:        arch.summary.Files.Changed,
		FilesUnmodified:     arch.summary.Files.Unchanged,
		DirsNew:             arch.summary.Dirs.New,
		DirsChanged:         arch.summary.Dirs.Changed,
		DirsUnmodified:      arch.summary.Dirs.Unchanged,
		DataBlobs:           arch.summary.ItemStats.DataBlobs,
		TreeBlobs:           arch.summary.ItemStats.TreeBlobs,
		DataAdded:           arch.summary.ItemStats.DataSize + arch.summary.ItemStats.TreeSize,
		DataAddedPacked:     arch.summary.ItemStats.DataSizeInRepo + arch.summary.ItemStats.TreeSizeInRepo,
		TotalFilesProcessed: arch.summary.Files.New + arch.summary.Files.Changed + arch.summary.Files.Unchanged,
		TotalBytesProcessed: arch.summary.ProcessedBytes,
	}

	if p := arch.Options.indexed; p != nil {
		if arch.checkpointErrors.Load() != 0 {
			return nil, restic.ID{}, nil, fmt.Errorf("incomplete indexed traversal")
		}
		if err := p.audit(ctx, arch.Repo, opts.ParentSnapshot, sn); err != nil {
			return nil, restic.ID{}, nil, err
		}
		if p.parent != nil {
			if p.policy == nil {
				sn.Summary = nil
			}
			return sn, restic.ID{}, arch.summary, nil
		}
	}

	id, err := data.SaveSnapshot(ctx, arch.Repo, sn)
	if err != nil {
		return nil, restic.ID{}, nil, err
	}

	return sn, id, arch.summary, nil
}
