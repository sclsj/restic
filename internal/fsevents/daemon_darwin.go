//go:build darwin && cgo

package fsevents

/*
#cgo LDFLAGS: -framework CoreServices
#include <CoreServices/CoreServices.h>
#include <dispatch/dispatch.h>
#include <stdlib.h>

extern void goFSEventsCallback(
	uintptr_t handle,
	size_t numEvents,
	char **eventPaths,
	FSEventStreamEventFlags *eventFlags,
	FSEventStreamEventId *eventIds
);

static void cFSEventsCallback(
	ConstFSEventStreamRef streamRef,
	void *clientCallBackInfo,
	size_t numEvents,
	void *eventPaths,
	const FSEventStreamEventFlags eventFlags[],
	const FSEventStreamEventId eventIds[]
) {
	(void)streamRef;
	goFSEventsCallback(
		(uintptr_t)clientCallBackInfo,
		numEvents,
		(char **)eventPaths,
		(FSEventStreamEventFlags *)eventFlags,
		(FSEventStreamEventId *)eventIds
	);
}

static FSEventStreamEventId fsEventsSinceNow(void) {
	return kFSEventStreamEventIdSinceNow;
}

static FSEventStreamRef createStream(
	CFMutableArrayRef pathsToWatch,
	uintptr_t handle,
	FSEventStreamEventId sinceWhen,
	CFTimeInterval latency
) {
	FSEventStreamContext ctx = {0, (void *)handle, NULL, NULL, NULL};
	FSEventStreamCreateFlags flags =
		kFSEventStreamCreateFlagFileEvents |
		kFSEventStreamCreateFlagNoDefer |
		kFSEventStreamCreateFlagWatchRoot;

	return FSEventStreamCreate(
		kCFAllocatorDefault,
		&cFSEventsCallback,
		&ctx,
		(CFArrayRef)pathsToWatch,
		sinceWhen,
		latency,
		flags
	);
}

static CFMutableArrayRef createCFPathArray(int count) {
	return CFArrayCreateMutable(kCFAllocatorDefault, count, &kCFTypeArrayCallBacks);
}

static void releaseCFPathArray(CFMutableArrayRef arr) {
	if (arr != NULL) {
		CFRelease(arr);
	}
}

static void appendCFPath(CFMutableArrayRef arr, const char *path) {
	CFStringRef str = CFStringCreateWithCString(kCFAllocatorDefault, path, kCFStringEncodingUTF8);
	if (str != NULL) {
		CFArrayAppendValue(arr, str);
		CFRelease(str);
	}
}

static dispatch_queue_t startStreamOnSerialQueue(FSEventStreamRef stream, const char *label) {
	dispatch_queue_t queue = dispatch_queue_create(label, DISPATCH_QUEUE_SERIAL);
	if (queue == NULL) {
		return NULL;
	}
	FSEventStreamSetDispatchQueue(stream, queue);
	if (!FSEventStreamStart(stream)) { dispatch_release(queue); return NULL; }
	return queue;
}

static void stopAndReleaseStream(FSEventStreamRef stream, dispatch_queue_t queue) {
	if (stream != NULL) {
		FSEventStreamStop(stream);
		FSEventStreamInvalidate(stream);
		FSEventStreamRelease(stream);
	}
	if (queue != NULL) {
		dispatch_release(queue);
	}
}
*/
import "C"

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime/cgo"
	"slices"
	"sync"
	"time"
	"unsafe"

	"github.com/restic/restic/internal/lockfile"
)

const (
	FlagMustScanSubDirs  uint32 = C.kFSEventStreamEventFlagMustScanSubDirs
	FlagUserDropped      uint32 = C.kFSEventStreamEventFlagUserDropped
	FlagKernelDropped    uint32 = C.kFSEventStreamEventFlagKernelDropped
	FlagEventIdsWrapped  uint32 = C.kFSEventStreamEventFlagEventIdsWrapped
	FlagHistoryDone      uint32 = C.kFSEventStreamEventFlagHistoryDone
	FlagRootChanged      uint32 = C.kFSEventStreamEventFlagRootChanged
	FlagMount            uint32 = C.kFSEventStreamEventFlagMount
	FlagUnmount          uint32 = C.kFSEventStreamEventFlagUnmount
	FlagItemCreated      uint32 = C.kFSEventStreamEventFlagItemCreated
	FlagItemRemoved      uint32 = C.kFSEventStreamEventFlagItemRemoved
	FlagItemRenamed      uint32 = C.kFSEventStreamEventFlagItemRenamed
	FlagItemModified     uint32 = C.kFSEventStreamEventFlagItemModified
	FlagItemXattrMod     uint32 = C.kFSEventStreamEventFlagItemXattrMod
	FlagItemClonedAtPath uint32 = 0x00400000 // kFSEventStreamEventFlagItemCloned (APFS clonefile)
)

// DaemonConfig configures the persistent macOS FSEvents monitoring daemon.
type DaemonConfig struct {
	SocketPath  string
	JournalPath string
	WatchPaths  []string
	Latency     time.Duration
}

// EventRecord is persisted as NDJSON in the crash-safe FSEvents WAL journal.
type EventRecord struct {
	WatchPaths []string `json:"watch_paths,omitempty"`
	Kind       string   `json:"kind,omitempty"` // "" / "event" or "meta"
	VolumeUUID string   `json:"volume_uuid,omitempty"`
	EventID    uint64   `json:"id"`
	Path       string   `json:"path,omitempty"`
	Flags      uint32   `json:"flags,omitempty"`
	UnixNS     int64    `json:"ts"`
}

// Daemon subscribes to macOS CoreServices FSEventStream and records changed paths
// so `restic backup --use-fsevents` avoids deep directory tree scans on incremental runs.
// Across daemon crashes or macOS reboots, it validates the volume's FSEvents UUID,
// replays missed events from /.fseventsd starting at its WAL watermark, and gates client
// queries until kFSEventStreamEventFlagHistoryDone arrives so partial replays are never served.
type Daemon struct {
	cfg                  DaemonConfig
	mu                   sync.Mutex
	volumeUUID           string
	minEventID           uint64
	lastID               uint64
	journal              *os.File
	journalLock          *os.File
	socketLock           *os.File
	journalFailed        bool
	coverageStart        uint64 // durable start of this watch epoch, never a highest-event hint
	events               []EventRecord
	dirty                map[string]uint32
	fullReq              bool
	coverageFailure      string // first observed failure of this watch epoch
	queriedThrough       uint64 // highest successfully delivered query boundary in this epoch
	replayedAfterRestart bool
	historyDone          bool
	historyReady         chan struct{}
	historyOnce          sync.Once
}

// NewDaemon initializes the persistent FSEvents daemon and replays any prior WAL cursor.
func NewDaemon(cfg DaemonConfig) (*Daemon, error) {
	if cfg.SocketPath == "" {
		cfg.SocketPath = DefaultSocketPath
	}
	if cfg.JournalPath == "" {
		cfg.JournalPath = DefaultJournalPath
	}
	if cfg.Latency <= 0 {
		cfg.Latency = 500 * time.Millisecond
	}
	if len(cfg.WatchPaths) == 0 {
		cfg.WatchPaths = []string{"/System/Volumes/Data/Users"}
	}
	if err := os.MkdirAll(filepath.Dir(cfg.JournalPath), 0700); err != nil {
		return nil, err
	}

	for i, root := range cfg.WatchPaths {
		abs, err := filepath.Abs(root)
		if err != nil {
			return nil, err
		}
		cfg.WatchPaths[i], err = filepath.EvalSymlinks(abs)
		if err != nil {
			return nil, err
		}
	}
	var volUUID string
	for _, root := range cfg.WatchPaths {
		uuid, err := GetVolumeUUID(root)
		if err != nil || uuid == "" || (volUUID != "" && volUUID != uuid) {
			return nil, fmt.Errorf("fsevents: cannot establish one volume for all watch roots")
		}
		volUUID = uuid
	}

	journalLock, err := lockfile.Acquire(cfg.JournalPath + ".lock")
	if err != nil { return nil, err }
	socketLock, err := lockfile.Acquire(cfg.SocketPath + ".lock")
	if err != nil { _ = journalLock.Close(); return nil, err }
	opened := false
	defer func() {
		if !opened { _ = socketLock.Close(); _ = journalLock.Close() }
	}()
	d := &Daemon{
		journalLock: journalLock,
		socketLock: socketLock,
		cfg:          cfg,
		volumeUUID:   volUUID,
		dirty:        make(map[string]uint32, 4096),
		historyReady: make(chan struct{}),
	}
	if err := d.replayJournal(); err != nil {
		return nil, err
	}

	flags := os.O_CREATE | os.O_WRONLY | os.O_APPEND
	if d.fullReq {
		flags = os.O_CREATE | os.O_WRONLY | os.O_TRUNC
	}
	f, err := os.OpenFile(cfg.JournalPath, flags, 0600)
	if err != nil {
		return nil, err
	}
	d.journal = f
	opened = true

	return d, nil
}

func (d *Daemon) replayJournal() error {
	f, err := os.Open(d.cfg.JournalPath)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()

	// A legacy or torn journal cannot certify coverage. A v2 epoch records
	// its original start boundary as its first durable record. Restart replays
	// from that boundary, NOT from the highest surviving event record.
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	valid := sc.Scan()
	var anchor EventRecord
	if valid {
		valid = json.Unmarshal(sc.Bytes(), &anchor) == nil &&
			anchor.Kind == "coverage-v2" && anchor.EventID > 0 &&
			anchor.VolumeUUID != "" && anchor.VolumeUUID == d.volumeUUID &&
			slices.Equal(anchor.WatchPaths, d.cfg.WatchPaths)
	}
	if err := sc.Err(); err != nil {
		return err
	}
	if !valid {
		d.fullReq = true
		return nil
	}
	d.coverageStart = anchor.EventID
	d.minEventID = anchor.EventID
	d.lastID = anchor.EventID
	d.replayedAfterRestart = true

	for sc.Scan() {
		var rec EventRecord
		if err := json.Unmarshal(sc.Bytes(), &rec); err != nil {
			d.fullReq = true
			break
		}
		if rec.Kind != "event" || rec.EventID == 0 || rec.EventID < anchor.EventID ||
			rec.Flags&(FlagEventIdsWrapped|FlagKernelDropped|FlagUserDropped|FlagRootChanged|FlagMount|FlagUnmount) != 0 {
			d.fullReq = true
			break
		}
		if rec.Path != "" {
			d.dirty[rec.Path] |= rec.Flags
			d.events = append(d.events, rec)
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	if d.fullReq {
		d.coverageStart = 0
		d.minEventID = 0
		d.lastID = 0
		d.events = nil
		d.dirty = make(map[string]uint32)
		d.replayedAfterRestart = false
	}
	return nil
}

// writeJournalRecord is called under d.mu during callbacks. Once a write
// fails, do not append later records or certify another incremental window.
// A restart must replay the whole original epoch from disk.
func (d *Daemon) writeJournalRecord(rec EventRecord) error {
	if d.journalFailed {
		return fmt.Errorf("fsevents: journal already failed")
	}
	b, err := json.Marshal(rec)
	if err == nil {
		if d.journal == nil {
			err = fmt.Errorf("fsevents: missing journal")
		} else {
			b = append(b, '\n')
			n, writeErr := d.journal.Write(b)
			err = writeErr
			if err == nil && n != len(b) {
				err = io.ErrShortWrite
			}
		}
	}
	if err != nil {
		d.journalFailed = true
		d.rejectCoverage(failureJournal)
	}
	return err
}

// Called with d.mu held, or during single-threaded startup. Keep the first
// failure even if later callbacks or journal writes fail for other reasons.
func (d *Daemon) rejectCoverage(reason string) {
	d.fullReq = true
	if d.coverageFailure == "" {
		d.coverageFailure = reason
	}
}

func (d *Daemon) checkEvent(flags uint32, id uint64, path string) {
	switch {
	case flags&FlagEventIdsWrapped != 0:
		d.rejectCoverage(failureWrapped)
	case flags&FlagKernelDropped != 0:
		d.rejectCoverage(failureKernelDrop)
	case flags&FlagUserDropped != 0:
		d.rejectCoverage(failureUserDrop)
	case flags&FlagRootChanged != 0:
		d.rejectCoverage(failureRoot)
	case flags&(FlagMount|FlagUnmount) != 0:
		d.rejectCoverage(failureMount)
	case flags&FlagHistoryDone != 0:
		return // The history marker itself needs neither a path nor an ID.
	case id == 0:
		d.rejectCoverage(failureZeroID)
	case path == "":
		d.rejectCoverage(failureEmptyPath)
	}
	if flags&(FlagEventIdsWrapped|FlagRootChanged|FlagMount|FlagUnmount) != 0 ||
		(flags&FlagHistoryDone == 0 && (id == 0 || path == "")) {
		// A cursor commit cannot repair an ambiguous source or ordering.
		d.journalFailed = true
	}
}

func (d *Daemon) markHistoryReady() {
	d.historyDone = true
	d.historyOnce.Do(func() { close(d.historyReady) })
}

//export goFSEventsCallback
func goFSEventsCallback(
	handle C.uintptr_t,
	numEvents C.size_t,
	eventPaths **C.char,
	eventFlags *C.FSEventStreamEventFlags,
	eventIds *C.FSEventStreamEventId,
) {
	d := cgo.Handle(handle).Value().(*Daemon)
	count := int(numEvents)
	paths := unsafe.Slice(eventPaths, count)
	flags := unsafe.Slice(eventFlags, count)
	ids := unsafe.Slice(eventIds, count)

	d.mu.Lock()
	defer d.mu.Unlock()

	now := time.Now().UnixNano()
	for i := 0; i < count; i++ {
		fl := uint32(flags[i])
		id := uint64(ids[i])

		if fl&FlagHistoryDone != 0 {
			d.checkEvent(fl, id, "")
			d.markHistoryReady()
			continue
		}

		p := C.GoString(paths[i])
		if id > 0 {
			// The retained-history floor is monotonic. A delayed callback must
			// never undo pruning and reauthorize an older cursor.
			if id > d.lastID {
				d.lastID = id
			}
		}
		d.checkEvent(fl, id, p)
		if p != "" {
			d.dirty[p] |= fl
			rec := EventRecord{Kind: "event", EventID: id, Path: p, Flags: fl, UnixNS: now}
			d.events = append(d.events, rec)
			_ = d.writeJournalRecord(rec) // failure permanently latches full-scan mode for this epoch
		}
	}
}

// Run starts both the FSEventStream dispatch queue and the local Unix domain socket IPC server.
func (d *Daemon) Run(ctx context.Context) error {
	defer func() {
		if d.journal != nil { _ = d.journal.Close() }
		if d.socketLock != nil { _ = d.socketLock.Close() }
		if d.journalLock != nil { _ = d.journalLock.Close() }
	}()
	cfArr := C.createCFPathArray(C.int(len(d.cfg.WatchPaths)))
	defer C.releaseCFPathArray(cfArr)
	for _, p := range d.cfg.WatchPaths {
		cs := C.CString(p)
		C.appendCFPath(cfArr, cs)
		C.free(unsafe.Pointer(cs))
	}

	sinceWhen := C.fsEventsSinceNow()
	freshStart := false
	if d.coverageStart > 0 && !d.fullReq {
		sinceWhen = C.FSEventStreamEventId(d.coverageStart)
	} else {
		freshStart = true
		// Starting fresh from now: anchor the daemon's coverage window at the current
		// kernel EventID and subscribe from that ID so no mutations are missed before
		// FSEventStreamStart and later events do not shift minEventID past valid cursors.
		cur := GetCurrentEventID()
		if cur > 0 {
			sinceWhen = C.FSEventStreamEventId(cur)
			d.minEventID = cur
			if cur > d.lastID {
				d.lastID = cur
			}
			d.coverageStart = cur
			meta := EventRecord{Kind: "coverage-v2", WatchPaths: d.cfg.WatchPaths, VolumeUUID: d.volumeUUID, EventID: cur, UnixNS: time.Now().UnixNano()}
			if err := d.writeJournalRecord(meta); err != nil {
				_ = d.journal.Close()
				return fmt.Errorf("fsevents: write coverage anchor: %w", err)
			}
			if err := d.journal.Sync(); err != nil {
				_ = d.journal.Close()
				return fmt.Errorf("fsevents: sync coverage anchor: %w", err)
			}
			// A new durable epoch supersedes an invalid old one. Its floor still
			// rejects every older baseline, and HistoryDone is required separately.
			d.fullReq = false
			d.coverageFailure = ""
		} else {
			_ = d.journal.Close()
			return fmt.Errorf("fsevents: no valid kernel event boundary")
		}
	}

	h := cgo.NewHandle(d)
	defer h.Delete()

	stream := C.createStream(cfArr, C.uintptr_t(h), sinceWhen, C.CFTimeInterval(d.cfg.Latency.Seconds()))
	if stream == nil {
		return fmt.Errorf("fsevents: FSEventStreamCreate returned nil")
	}

	qLabel := C.CString("com.restic.fseventsd")
	defer C.free(unsafe.Pointer(qLabel))
	queue := C.startStreamOnSerialQueue(stream, qLabel)
	if queue == nil {
		C.FSEventStreamRelease(stream)
		return fmt.Errorf("fsevents: unable to start stream")
	}

	defer func() {
		C.stopAndReleaseStream(stream, queue)
		if d.journal != nil {
			_ = d.journal.Sync()
			_ = d.journal.Close()
		}
	}()

	if freshStart {
		// Flush the fresh stream so FlagHistoryDone is delivered before serving IPC calls.
		C.FSEventStreamFlushSync(stream)
		select {
		case <-d.historyReady:
		case <-time.After(1 * time.Second):
		}
	}

	// An older daemon may not participate in the new sidecar locking protocol.
	// Do not unlink a socket that still belongs to a listening process.
	if conn, err := net.DialTimeout("unix", d.cfg.SocketPath, 200*time.Millisecond); err == nil {
		_ = conn.Close()
		return fmt.Errorf("fsevents: socket already has a listening daemon")
	}
	_ = os.Remove(d.cfg.SocketPath)
	if err := os.MkdirAll(filepath.Dir(d.cfg.SocketPath), 0755); err != nil {
		return fmt.Errorf("fsevents: mkdir socket dir: %w", err)
	}
	ln, err := net.Listen("unix", d.cfg.SocketPath)
	if err != nil {
		return fmt.Errorf("fsevents: listen %s: %w", d.cfg.SocketPath, err)
	}
	_ = os.Chmod(d.cfg.SocketPath, 0660)
	defer func() {
		_ = ln.Close()
		_ = os.Remove(d.cfg.SocketPath)
	}()

	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()

	var clients sync.WaitGroup
	defer clients.Wait()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			continue
		}
		clients.Go(func() { d.handleClient(conn, stream) })
	}
}

func (d *Daemon) handleClient(conn net.Conn, stream C.FSEventStreamRef) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	var req IPCRequest
	if err := json.NewDecoder(conn).Decode(&req); err != nil {
		return
	}

	// Gate query requests until post-crash/post-reboot historical replay finishes so
	// backups never receive an incomplete dirty set right after daemon startup.
	var watermark uint64
	if req.Op == "query" {
		select {
		case <-d.historyReady:
		case <-time.After(5 * time.Second):
		}
		// Flush through a boundary sampled before the flush. Callbacks take d.mu.
		watermark = GetCurrentEventID()
		C.FSEventStreamFlushSync(stream)
	}

	d.mu.Lock()
	var resp IPCResponse
	resp.CoverageFailure = d.coverageFailure

	switch req.Op {
	case "status":
		resp.CurrentEventID = d.lastID
		resp.MinEventID = d.minEventID
		resp.VolumeUUID = d.volumeUUID
		resp.FullScanRequired = d.fullReq
		resp.HistoryDone = d.historyDone
		resp.ReplayedAfterRestart = d.replayedAfterRestart
		resp.PID = os.Getpid()
		resp.DirtyCount = len(d.dirty)
		resp.WatchPaths = append([]string(nil), d.cfg.WatchPaths...)
		if d.replayedAfterRestart {
			resp.Mode = string(ModeInterruptedDaemon)
		} else {
			resp.Mode = string(ModeLiveDaemon)
		}

	case "query":
		resp.WatchPaths = d.cfg.WatchPaths
		resp.CurrentEventID = watermark
		resp.MinEventID = d.minEventID
		resp.VolumeUUID = d.volumeUUID
		resp.HistoryDone = d.historyDone
		resp.ReplayedAfterRestart = d.replayedAfterRestart
		if d.replayedAfterRestart {
			resp.Mode = string(ModeInterruptedDaemon)
		} else {
			resp.Mode = string(ModeLiveDaemon)
		}

		uuidMismatch := req.VolumeUUID != "" && d.volumeUUID != "" && req.VolumeUUID != d.volumeUUID
		cursorTooOld := d.minEventID > 0 && req.SinceEventID > 0 && req.SinceEventID < d.minEventID
		resp.FullScanRequired = d.fullReq || d.journalFailed || !d.historyDone || d.coverageStart == 0 || req.SinceEventID == 0 || req.SinceEventID > watermark || uuidMismatch || cursorTooOld

		if !resp.FullScanRequired {
			coalesced := make(map[string]uint32, len(d.dirty))
			if len(d.events) > 0 {
				for _, ev := range d.events {
					if ev.EventID >= req.SinceEventID {
						coalesced[ev.Path] |= ev.Flags
					}
				}
			} else {
				for p, fl := range d.dirty {
					coalesced[p] = fl
				}
			}
			resp.DirtyPaths = make([]DirtyEntry, 0, len(coalesced))
			for p, fl := range coalesced {
				resp.DirtyPaths = append(resp.DirtyPaths, DirtyEntry{
					Path:            p,
					MustScanSubDirs: d.replayedAfterRestart || fl&(FlagMustScanSubDirs|FlagItemRenamed) != 0,
					Cloned:          fl&FlagItemClonedAtPath != 0,
					Flags:           fl,
				})
			}
			resp.DirtyCount = len(resp.DirtyPaths)
			if watermark > d.queriedThrough { d.queriedThrough = watermark }
		}

	case "commit":
		if d.mayPrune(req.CommitEventID) {
			// Prune events already covered by the committed backup while retaining any
			// mutations that arrived after CommitEventID (e.g. during upload).
			kept := d.events[:0]
			newDirty := make(map[string]uint32, len(d.dirty))
			for _, ev := range d.events {
				if ev.EventID >= req.CommitEventID {
					kept = append(kept, ev)
					newDirty[ev.Path] |= ev.Flags
				}
			}
			if len(kept) == 0 {
				d.events = nil
			} else {
				d.events = kept
			}
			d.dirty = newDirty
			if req.CommitEventID > d.minEventID {
				d.minEventID = req.CommitEventID
			}
			// Keep restart provenance: historical replay can contain coarse
			// paths even after a commit, so they must remain recursive.
		}
		resp.CurrentEventID = d.lastID
		resp.MinEventID = d.minEventID
		resp.VolumeUUID = d.volumeUUID
		resp.HistoryDone = d.historyDone
		resp.FullScanRequired = d.fullReq || d.journalFailed
	}
	d.mu.Unlock()

	_ = json.NewEncoder(conn).Encode(resp)
}


// mayPrune is evaluated under d.mu. A cursor commit is not a repair operation:
// it cannot clear a lost-history latch or advance beyond delivered evidence.
// A new durable epoch (or a disk-history fallback in the client) is needed.
func (d *Daemon) mayPrune(id uint64) bool {
	return !d.fullReq && !d.journalFailed && d.historyDone && d.coverageStart>0 &&
		id>=d.minEventID && id>=d.coverageStart && id<=d.queriedThrough
}
