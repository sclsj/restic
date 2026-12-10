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
	"net"
	"os"
	"path/filepath"
	"runtime/cgo"
	"slices"
	"sync"
	"time"
	"unsafe"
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
	events               []EventRecord
	dirty                map[string]uint32
	fullReq              bool
	fullReqEventID       uint64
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
	volUUID, _ := GetVolumeUUID(cfg.WatchPaths[0])

	d := &Daemon{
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

	if volUUID != "" {
		meta := EventRecord{Kind: "meta", WatchPaths: cfg.WatchPaths, VolumeUUID: volUUID, EventID: d.lastID, UnixNS: time.Now().UnixNano()}
		if b, mErr := json.Marshal(meta); mErr == nil {
			_, _ = d.journal.Write(append(b, '\n'))
		}
	}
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

	var journalUUID string
	var watchPaths []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		var rec EventRecord
		if err := json.Unmarshal(sc.Bytes(), &rec); err != nil {
			d.fullReq = true
			continue
		}
		if rec.Kind == "meta" {
			watchPaths = rec.WatchPaths
			if rec.VolumeUUID != "" {
				journalUUID = rec.VolumeUUID
			}
			if rec.EventID > 0 {
				if d.minEventID == 0 || rec.EventID < d.minEventID {
					d.minEventID = rec.EventID
				}
				if rec.EventID > d.lastID {
					d.lastID = rec.EventID
				}
			}
			continue
		}
		if rec.Flags&(FlagEventIdsWrapped|FlagKernelDropped|FlagUserDropped|FlagRootChanged) != 0 {
			d.fullReq = true
		}
		if rec.EventID > 0 {
			if d.minEventID == 0 || rec.EventID < d.minEventID {
				d.minEventID = rec.EventID
			}
			if rec.EventID > d.lastID {
				d.lastID = rec.EventID
			}
		}
		if rec.Path != "" {
			d.dirty[rec.Path] |= rec.Flags
			d.events = append(d.events, rec)
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}

	// If the volume FSEvents UUID changed (reformat/restore), invalidate stale WAL cursors.
	if !slices.Equal(watchPaths, d.cfg.WatchPaths) || journalUUID != d.volumeUUID {
		d.dirty = make(map[string]uint32, 1024)
		d.events = nil
		d.minEventID = 0
		d.lastID = 0
		d.fullReq = true
		return nil
	}

	if d.lastID > 0 {
		d.replayedAfterRestart = true
	}
	return nil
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
			d.markHistoryReady()
			continue
		}

		p := C.GoString(paths[i])
		if id > 0 {
			if d.minEventID == 0 || id < d.minEventID {
				d.minEventID = id
			}
			if id > d.lastID {
				d.lastID = id
			}
		}
		if fl&(FlagEventIdsWrapped|FlagKernelDropped|FlagUserDropped|FlagRootChanged) != 0 {
			d.fullReq = true
			if id > d.fullReqEventID {
				d.fullReqEventID = id
			} else if d.lastID > d.fullReqEventID {
				d.fullReqEventID = d.lastID
			}
		}
		if p != "" {
			d.dirty[p] |= fl
			rec := EventRecord{EventID: id, Path: p, Flags: fl, UnixNS: now}
			d.events = append(d.events, rec)
			if b, err := json.Marshal(rec); err == nil && d.journal != nil {
				_, _ = d.journal.Write(append(b, '\n'))
			}
		}
	}
}

// Run starts both the FSEventStream dispatch queue and the local Unix domain socket IPC server.
func (d *Daemon) Run(ctx context.Context) error {
	cfArr := C.createCFPathArray(C.int(len(d.cfg.WatchPaths)))
	defer C.releaseCFPathArray(cfArr)
	for _, p := range d.cfg.WatchPaths {
		cs := C.CString(p)
		C.appendCFPath(cfArr, cs)
		C.free(unsafe.Pointer(cs))
	}

	sinceWhen := C.fsEventsSinceNow()
	freshStart := false
	if d.lastID > 0 && !d.fullReq {
		sinceWhen = C.FSEventStreamEventId(d.lastID)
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
			if d.fullReq {
				d.fullReqEventID = cur
			}
			if d.journal != nil {
				meta := EventRecord{Kind: "meta", WatchPaths: d.cfg.WatchPaths, VolumeUUID: d.volumeUUID, EventID: cur, UnixNS: time.Now().UnixNano()}
				if b, mErr := json.Marshal(meta); mErr == nil {
					_, _ = d.journal.Write(append(b, '\n'))
				}
			}
		} else {
			d.markHistoryReady()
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
		resp.FullScanRequired = d.fullReq || !d.historyDone || req.SinceEventID == 0 || uuidMismatch || cursorTooOld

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
					MustScanSubDirs: fl&(FlagMustScanSubDirs|FlagItemRenamed) != 0,
					Cloned:          fl&FlagItemClonedAtPath != 0,
					Flags:           fl,
				})
			}
			resp.DirtyCount = len(resp.DirtyPaths)
		}

	case "commit":
		if req.CommitEventID > 0 {
			// Prune events already covered by the committed backup while retaining any
			// mutations that arrived after CommitEventID (e.g. during upload).
			kept := d.events[:0]
			newDirty := make(map[string]uint32, len(d.dirty))
			for _, ev := range d.events {
				if ev.EventID > req.CommitEventID {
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
			if d.fullReq && req.CommitEventID >= d.fullReqEventID {
				d.fullReq = false
				d.fullReqEventID = 0
			}
			d.replayedAfterRestart = false
		}
		resp.CurrentEventID = d.lastID
		resp.MinEventID = d.minEventID
		resp.VolumeUUID = d.volumeUUID
		resp.HistoryDone = d.historyDone
	}
	d.mu.Unlock()

	_ = json.NewEncoder(conn).Encode(resp)
}
