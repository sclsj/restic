//go:build darwin && cgo

package fsevents

/*
#cgo LDFLAGS: -framework CoreServices
#include <CoreServices/CoreServices.h>
#include <dispatch/dispatch.h>
#include <stdlib.h>

extern void goFSEventsHistoryCallback(
	uintptr_t handle,
	size_t numEvents,
	char **eventPaths,
	FSEventStreamEventFlags *eventFlags,
	FSEventStreamEventId *eventIds
);

static void cFSEventsHistoryCallback(
	ConstFSEventStreamRef streamRef,
	void *clientCallBackInfo,
	size_t numEvents,
	void *eventPaths,
	const FSEventStreamEventFlags eventFlags[],
	const FSEventStreamEventId eventIds[]
) {
	(void)streamRef;
	goFSEventsHistoryCallback(
		(uintptr_t)clientCallBackInfo,
		numEvents,
		(char **)eventPaths,
		(FSEventStreamEventFlags *)eventFlags,
		(FSEventStreamEventId *)eventIds
	);
}

static FSEventStreamEventId fsEventsCurrentEventId(void) {
	return FSEventsGetCurrentEventId();
}

static FSEventStreamEventId fsEventsLastIdBeforeTime(dev_t dev, CFAbsoluteTime t) {
	return FSEventsGetLastEventIdForDeviceBeforeTime(dev, t);
}

static char *fsEventsCopyDeviceUUIDString(dev_t dev) {
	CFUUIDRef uuid = FSEventsCopyUUIDForDevice(dev);
	if (uuid == NULL) {
		return NULL;
	}
	CFStringRef str = CFUUIDCreateString(kCFAllocatorDefault, uuid);
	CFRelease(uuid);
	if (str == NULL) {
		return NULL;
	}
	CFIndex maxLen = CFStringGetMaximumSizeForEncoding(CFStringGetLength(str), kCFStringEncodingUTF8) + 1;
	char *buf = (char *)malloc((size_t)maxLen);
	if (buf == NULL) {
		CFRelease(str);
		return NULL;
	}
	if (!CFStringGetCString(str, buf, maxLen, kCFStringEncodingUTF8)) {
		free(buf);
		CFRelease(str);
		return NULL;
	}
	CFRelease(str);
	return buf;
}

static FSEventStreamRef createHistoryStream(
	CFMutableArrayRef pathsToWatch,
	uintptr_t handle,
	FSEventStreamEventId sinceWhen, dev_t device
) {
	FSEventStreamContext ctx = {0, (void *)handle, NULL, NULL, NULL};
	// Note: historical replay from macOS's on-disk /.fseventsd database is naturally
	// directory-level (coarse). Including FileEvents still surfaces file-level events
	// when buffered, while HistoryDone marks exact completion of the on-disk replay.
	FSEventStreamCreateFlags flags =
		kFSEventStreamCreateFlagFileEvents |
		kFSEventStreamCreateFlagNoDefer |
		kFSEventStreamCreateFlagWatchRoot;

	if (device != 0) {
		return FSEventStreamCreateRelativeToDevice(kCFAllocatorDefault,
			&cFSEventsHistoryCallback, &ctx, device, (CFArrayRef)pathsToWatch,
			sinceWhen, 0.05, flags | kFSEventStreamCreateFlagFullHistory);
	}
	return FSEventStreamCreate(
		kCFAllocatorDefault,
		&cFSEventsHistoryCallback,
		&ctx,
		(CFArrayRef)pathsToWatch,
		sinceWhen,
		0.05,
		flags
	);
}

static CFMutableArrayRef histCreateCFPathArray(int count) {
	return CFArrayCreateMutable(kCFAllocatorDefault, count, &kCFTypeArrayCallBacks);
}

static void histReleaseCFPathArray(CFMutableArrayRef arr) {
	if (arr != NULL) {
		CFRelease(arr);
	}
}

static int histAppendCFPath(CFMutableArrayRef arr, const char *path) {
	CFStringRef str = CFStringCreateWithCString(kCFAllocatorDefault, path, kCFStringEncodingUTF8);
	if (str != NULL) {
		CFArrayAppendValue(arr, str);
		CFRelease(str);
		return 1;
	}
	return 0;
}

static dispatch_queue_t histStartStream(FSEventStreamRef stream, const char *label) {
	dispatch_queue_t queue = dispatch_queue_create(label, DISPATCH_QUEUE_SERIAL);
	if (queue == NULL) {
		return NULL;
	}
	FSEventStreamSetDispatchQueue(stream, queue);
	if (!FSEventStreamStart(stream)) { dispatch_release(queue); return NULL; }
	return queue;
}

static void histBarrier(void *unused) { (void)unused; }

static void histStopStream(FSEventStreamRef stream, dispatch_queue_t queue) {
	if (stream != NULL) {
		FSEventStreamStop(stream);
		FSEventStreamInvalidate(stream);
		dispatch_sync_f(queue, NULL, histBarrier);
		FSEventStreamRelease(stream);
	}
	if (queue != NULL) {
		dispatch_release(queue);
	}
}
*/
import "C"

import (
	"context"
	"fmt"
	"runtime/cgo"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// cfAbsoluteTimeEpoch is 2001-01-01 00:00:00 UTC (CoreFoundation CFAbsoluteTime reference date).
var cfAbsoluteTimeEpoch = time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)

// GetCurrentEventID queries macOS CoreServices for the current monotonic 64-bit FSEvents ID.
func GetCurrentEventID() uint64 {
	return uint64(C.fsEventsCurrentEventId())
}

// GetVolumeUUID returns the persistent FSEvents UUID of the volume backing path.
// If a disk is reformatted or restored, this UUID changes so stale cursors trigger a safe full scan.
func GetVolumeUUID(path string) (string, error) {
	var st syscall.Stat_t
	if err := syscall.Stat(path, &st); err != nil {
		return "", fmt.Errorf("fsevents: stat %q: %w", path, err)
	}
	cs := C.fsEventsCopyDeviceUUIDString(C.dev_t(st.Dev))
	if cs == nil {
		return "", fmt.Errorf("fsevents: FSEventsCopyUUIDForDevice returned nil for %q (dev=%d)", path, st.Dev)
	}
	defer C.free(unsafe.Pointer(cs))
	return C.GoString(cs), nil
}

// LookupEventIDBeforeTime queries macOS's on-disk /.fseventsd database for the last
// FSEventStreamEventId recorded on path's volume before timestamp t.
// This allows incremental backups even when restic fseventsd was never running, by
// anchoring replay to the parent restic snapshot's timestamp.
func LookupEventIDBeforeTime(path string, t time.Time) (uint64, error) {
	var st syscall.Stat_t
	if err := syscall.Stat(path, &st); err != nil {
		return 0, fmt.Errorf("fsevents: stat %q: %w", path, err)
	}
	cfTime := C.CFAbsoluteTime(t.UTC().Sub(cfAbsoluteTimeEpoch).Seconds())
	id := uint64(C.fsEventsLastIdBeforeTime(C.dev_t(st.Dev), cfTime))
	return id, nil
}

// DataEventID uses the device API's POSIX seconds (unlike most CoreFoundation
// APIs). Capture this before creating the snapshot, never from its timestamp.
func DataEventID() uint64 {
	var st syscall.Stat_t
	if syscall.Stat(apfsDataVolumePrefix, &st) != nil || st.Dev == 0 {
		return 0
	}
	id := uint64(C.fsEventsLastIdBeforeTime(C.dev_t(st.Dev), C.CFAbsoluteTime(time.Now().Unix())))
	if id == ^uint64(0) {
		return 0
	} // kFSEventStreamEventIdSinceNow cannot identify a baseline.
	return id
}

type historyCollector struct {
	device      bool
	boundary    uint64
	overlap     bool
	mu          sync.Mutex
	dirty       map[string]uint32
	devicePaths pathCover
	lastID      uint64
	fullReq     bool
	historyDone bool
	doneCh      chan struct{}
	doneOnce    sync.Once
}

//export goFSEventsHistoryCallback
func goFSEventsHistoryCallback(
	handle C.uintptr_t,
	numEvents C.size_t,
	eventPaths **C.char,
	eventFlags *C.FSEventStreamEventFlags,
	eventIds *C.FSEventStreamEventId,
) {
	hc := cgo.Handle(handle).Value().(*historyCollector)
	count := int(numEvents)
	paths := unsafe.Slice(eventPaths, count)
	flags := unsafe.Slice(eventFlags, count)
	ids := unsafe.Slice(eventIds, count)

	hc.mu.Lock()
	defer hc.mu.Unlock()

	for i := 0; i < count; i++ {
		fl := uint32(flags[i])
		id := uint64(ids[i])

		var p string
		if fl&FlagHistoryDone == 0 {
			p = C.GoString(paths[i])
		}
		hc.collectEvent(id, fl, p)
	}
}

// collectEvent runs under hc.mu in the native callback.
func (hc *historyCollector) collectEvent(id uint64, fl uint32, p string) {
	if fl&(FlagEventIdsWrapped|FlagKernelDropped|FlagUserDropped|FlagRootChanged) != 0 {
		hc.fullReq = true
	}
	if fl&FlagHistoryDone != 0 {
		hc.historyDone = true
		hc.doneOnce.Do(func() { close(hc.doneCh) })
		return
	}

	if id > hc.lastID {
		hc.lastID = id
	}
	if hc.device {
		// Relative streams report mount paths too. The previous and current
		// mount table are separately invalidated by DataCoverage.
		if id > 0 && id <= hc.boundary && !hc.historyDone {
			hc.overlap = true
		}
		if id == 0 || hc.fullReq || !hc.devicePaths.addDeviceEvent(p, fl) {
			hc.fullReq = true
		}
		return
	}
	if id == 0 || fl&(FlagMount|FlagUnmount) != 0 {
		hc.fullReq = true
	}
	if p != "" {
		hc.dirty[p] |= fl
	} else {
		hc.fullReq = true
	}
}

// ReplayFromDisk directly reads macOS's persistent on-disk /.fseventsd database from
// sinceEventID up to kFSEventStreamEventFlagHistoryDone without requiring restic fseventsd
// to be running. Because /.fseventsd stores coarse folder-level logs, returned paths are
// typically directories (forcing restic to stat those dirty folders while still skipping
// all clean sibling subtrees).
func ReplayFromDisk(ctx context.Context, watchPaths []string, sinceEventID uint64, expectedVolumeUUID string) (*IPCResponse, error) {
	return replayHistory(ctx, watchPaths, sinceEventID, expectedVolumeUUID, 0)
}

func ReplayDataVolume(ctx context.Context, paths []string, since uint64, uuid string) (*IPCResponse, error) {
	if len(paths) != 1 || paths[0] != apfsDataVolumePrefix || uuid == "" || since <= 1 {
		return nil, fmt.Errorf("invalid Data volume history request")
	}
	var st syscall.Stat_t
	if err := syscall.Stat(apfsDataVolumePrefix, &st); err != nil || st.Dev == 0 {
		return nil, fmt.Errorf("unknown Data volume device")
	}
	return replayHistory(ctx, paths, since, uuid, C.dev_t(st.Dev))
}

func replayHistory(ctx context.Context, watchPaths []string, sinceEventID uint64, expectedVolumeUUID string, device C.dev_t) (*IPCResponse, error) {
	if len(watchPaths) == 0 {
		return nil, fmt.Errorf("fsevents: ReplayFromDisk requires at least one watch path")
	}

	currentID := GetCurrentEventID
	if device != 0 {
		currentID = DataEventID
	}
	curID := currentID()
	volUUID, _ := GetVolumeUUID(watchPaths[0])
	if expectedVolumeUUID != "" && volUUID != "" && volUUID != expectedVolumeUUID {
		return &IPCResponse{
			CurrentEventID:   curID,
			VolumeUUID:       volUUID,
			FullScanRequired: true,
			HistoryDone:      true,
			Mode:             string(ModeFullScanFallback),
		}, nil
	}

	if sinceEventID == 0 || sinceEventID > curID {
		return &IPCResponse{
			CurrentEventID:   curID,
			VolumeUUID:       volUUID,
			FullScanRequired: true,
			HistoryDone:      true,
			Mode:             string(ModeFullScanFallback),
		}, nil
	}

	// Even equal event IDs are not a proof of delivery: establish a stream and flush it.
	cfArr := C.histCreateCFPathArray(C.int(len(watchPaths)))
	if cfArr == nil {
		return nil, fmt.Errorf("cannot allocate FSEvents watch array")
	}
	defer C.histReleaseCFPathArray(cfArr)
	start := sinceEventID
	if device != 0 {
		// Apple's device-root watch is one empty relative path. Require an
		// overlapping historical event so a purged log cannot look clean.
		watchPaths = []string{""}
		start--
	}
	for _, p := range watchPaths {
		cs := C.CString(p)
		ok := C.histAppendCFPath(cfArr, cs)
		C.free(unsafe.Pointer(cs))
		if ok == 0 {
			return nil, fmt.Errorf("invalid FSEvents watch path")
		}
	}

	hc := &historyCollector{
		device:   device != 0,
		boundary: sinceEventID,
		lastID:   sinceEventID,
		doneCh:   make(chan struct{}),
	}
	if hc.device {
		hc.devicePaths = newPathCover(maxEventPaths, maxEventBytes, false)
	} else {
		hc.dirty = make(map[string]uint32, 1024)
	}
	h := cgo.NewHandle(hc)
	defer h.Delete()

	stream := C.createHistoryStream(cfArr, C.uintptr_t(h), C.FSEventStreamEventId(start), device)
	if stream == nil {
		return nil, fmt.Errorf("fsevents: FSEventStreamCreate for disk history replay returned nil")
	}

	qLabel := C.CString("com.restic.fsevents.history")
	defer C.free(unsafe.Pointer(qLabel))
	queue := C.histStartStream(stream, qLabel)
	if queue == nil {
		C.FSEventStreamRelease(stream)
		return nil, fmt.Errorf("fsevents: unable to start history stream")
	}
	defer C.histStopStream(stream, queue)

	return hc.finishReplay(ctx, curID, volUUID, expectedVolumeUUID, func() uint64 {
		// Only certify a boundary sampled before synchronous delivery.
		finalID := currentID()
		C.FSEventStreamFlushSync(stream)
		return finalID
	}, GetVolumeUUID)
}

// finishReplay waits for historical delivery and validates the entire window
// before exposing any collected path, including paths grouped under pressure.
func (hc *historyCollector) finishReplay(ctx context.Context, curID uint64, volUUID, expectedVolumeUUID string,
	flush func() uint64, volumeUUID func(string) (string, error)) (*IPCResponse, error) {
	timeoutCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	select {
	case <-hc.doneCh:
	case <-timeoutCtx.Done():
		return &IPCResponse{
			CurrentEventID:   curID,
			VolumeUUID:       volUUID,
			FullScanRequired: true,
			HistoryDone:      false,
			Mode:             string(ModeFullScanFallback),
		}, fmt.Errorf("fsevents: disk history replay timed out waiting for HistoryDone: %w", timeoutCtx.Err())
	}

	finalID := flush()
	hc.mu.Lock()
	defer hc.mu.Unlock()
	if finalID < curID {
		hc.fullReq = true
	}
	if hc.device {
		hc.dirty = hc.devicePaths.paths
		uuid, err := volumeUUID(apfsDataVolumePrefix)
		if !hc.overlap || err != nil || uuid != expectedVolumeUUID || hc.fullReq {
			return nil, fmt.Errorf("Data history incomplete (overlap=%t, same volume=%t, unsafe events=%t, paths=%d)", hc.overlap, err == nil && uuid == expectedVolumeUUID, hc.fullReq, len(hc.dirty))
		}
	}

	resp := &IPCResponse{
		CurrentEventID:     finalID,
		VolumeUUID:         volUUID,
		FullScanRequired:   hc.fullReq,
		HistoryDone:        hc.historyDone,
		Mode:               string(ModeDiskHistory),
		DirtyPaths:         make([]DirtyEntry, 0, len(hc.dirty)),
		HistoryCompactions: hc.devicePaths.compactions,
	}
	for p, fl := range hc.dirty {
		resp.DirtyPaths = append(resp.DirtyPaths, DirtyEntry{
			Path:            p,
			MustScanSubDirs: true, // historical events can be coarse
			Cloned:          fl&FlagItemClonedAtPath != 0,
			Flags:           fl,
		})
	}
	return resp, nil
}
