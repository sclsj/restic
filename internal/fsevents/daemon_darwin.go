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
	FSEventStreamStart(stream);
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
	EventID uint64 `json:"id"`
	Path    string `json:"path"`
	Flags   uint32 `json:"flags"`
	UnixNS  int64  `json:"ts"`
}

// Daemon subscribes to macOS CoreServices FSEventStream and records changed paths
// so `restic backup --use-fsevents` avoids deep directory tree scans on incremental runs.
type Daemon struct {
	cfg     DaemonConfig
	mu      sync.Mutex
	lastID  uint64
	journal *os.File
	dirty   map[string]uint32
	fullReq bool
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
	if err := os.MkdirAll(filepath.Dir(cfg.JournalPath), 0700); err != nil {
		return nil, err
	}

	d := &Daemon{
		cfg:   cfg,
		dirty: make(map[string]uint32, 4096),
	}
	if err := d.replayJournal(); err != nil {
		return nil, err
	}

	f, err := os.OpenFile(cfg.JournalPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return nil, err
	}
	d.journal = f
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

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var rec EventRecord
		if err := json.Unmarshal(sc.Bytes(), &rec); err != nil {
			continue
		}
		if rec.EventID > d.lastID {
			d.lastID = rec.EventID
		}
		d.dirty[rec.Path] |= rec.Flags
	}
	return sc.Err()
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
		p := C.GoString(paths[i])
		fl := uint32(flags[i])
		id := uint64(ids[i])

		if id > d.lastID {
			d.lastID = id
		}
		if fl&(FlagEventIdsWrapped|FlagKernelDropped|FlagUserDropped|FlagRootChanged) != 0 {
			d.fullReq = true
		}
		d.dirty[p] |= fl

		rec := EventRecord{EventID: id, Path: p, Flags: fl, UnixNS: now}
		if b, err := json.Marshal(rec); err == nil && d.journal != nil {
			_, _ = d.journal.Write(append(b, '\n'))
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
	if d.lastID > 0 {
		sinceWhen = C.FSEventStreamEventId(d.lastID)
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

	defer func() {
		C.stopAndReleaseStream(stream, queue)
		if d.journal != nil {
			_ = d.journal.Sync()
			_ = d.journal.Close()
		}
	}()

	_ = os.Remove(d.cfg.SocketPath)
	ln, err := net.Listen("unix", d.cfg.SocketPath)
	if err != nil {
		return fmt.Errorf("fsevents: listen %s: %w", d.cfg.SocketPath, err)
	}
	defer func() {
		_ = ln.Close()
		_ = os.Remove(d.cfg.SocketPath)
	}()

	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()

	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			continue
		}
		go d.handleClient(conn)
	}
}

func (d *Daemon) handleClient(conn net.Conn) {
	defer conn.Close()
	var req IPCRequest
	if err := json.NewDecoder(conn).Decode(&req); err != nil {
		return
	}

	d.mu.Lock()
	var resp IPCResponse
	switch req.Op {
	case "query":
		resp.CurrentEventID = d.lastID
		resp.FullScanRequired = d.fullReq || req.SinceEventID == 0
		resp.DirtyPaths = make([]DirtyEntry, 0, len(d.dirty))
		for p, fl := range d.dirty {
			resp.DirtyPaths = append(resp.DirtyPaths, DirtyEntry{
				Path:            p,
				MustScanSubDirs: fl&FlagMustScanSubDirs != 0,
				Cloned:          fl&FlagItemClonedAtPath != 0,
				Flags:           fl,
			})
		}
	case "commit":
		if req.CommitEventID >= d.lastID {
			d.dirty = make(map[string]uint32, 1024)
			d.fullReq = false
		}
		resp.CurrentEventID = d.lastID
	}
	d.mu.Unlock()

	_ = json.NewEncoder(conn).Encode(resp)
}
