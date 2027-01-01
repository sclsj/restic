// Disposable hosted fixtures only. Never enumerate the system process table.
#include <CoreServices/CoreServices.h>
#include <dispatch/dispatch.h>
#include <errno.h>
#include <fcntl.h>
#include <libproc.h>
#include <stdatomic.h>
#include <stdint.h>
#include <time.h>
#include <stdlib.h>
#include <string.h>
#include <sys/proc_info.h>
#include <sys/stat.h>
#include <unistd.h>

uint64_t fixture_start(int pid) {
    struct proc_bsdinfo b = {0};
    if (pid <= 1 || proc_pidinfo(pid, PROC_PIDTBSDINFO, 0, &b, sizeof b) != sizeof b)
        return 0;
    if (pid != getpid() && b.pbi_ppid != (uint32_t)getpid())
        return 0;
    return b.pbi_start_tvsec * UINT64_C(1000000) + b.pbi_start_tvusec;
}

struct objects {
    uint32_t dev;
    uint64_t *ids;
    int count, capacity;
};

static int collect(struct objects *out, const struct vinfo_stat *v) {
    if ((uint32_t)v->vst_dev != out->dev || !S_ISREG(v->vst_mode)) return 0;
    if (!v->vst_ino) return -EIO;
    if (out->count == out->capacity) return -ENOSPC;
    out->ids[out->count++] = v->vst_ino;
    return 0;
}

static int descriptors(int pid, struct objects *out) {
    // PROC_PIDLISTFDS can return only a prefix if the table does not fit.
    struct proc_fdinfo fds[4096];
    int bytes = proc_pidinfo(pid, PROC_PIDLISTFDS, 0, fds, sizeof fds);
    if (bytes <= 0 || (size_t)bytes >= sizeof fds || bytes % sizeof fds[0])
        return -EIO;
    for (size_t i = 0; i < (size_t)bytes / sizeof fds[0]; i++) {
        if (fds[i].proc_fdtype != PROX_FDTYPE_VNODE) continue;
        struct vnode_fdinfo v = {0};
        if (proc_pidfdinfo(pid, fds[i].proc_fd, PROC_PIDFDVNODEINFO, &v, sizeof v) != sizeof v)
            return -EIO;
        if (v.pfi.fi_openflags & FWRITE) {
            int err = collect(out, &v.pvi.vi_stat);
            if (err) return err;
        }
    }
    return 0;
}

static int mappings(int pid, struct objects *out) {
    // Walk all regions. The private file-only query (22) can report EINVAL
    // before the end of the map. Even with the ordinary iterator, check the
    // terminal address against a separate region lookup without vnode paths.
    uint64_t address = 0;
    for (int i = 0; i < 65536; i++) {
        struct proc_regionwithpathinfo region = {0};
        errno = 0;
        int bytes = proc_pidinfo(pid, PROC_PIDREGIONPATHINFO, address, &region, sizeof region);
        if (bytes <= 0) {
            if (!address || errno != EINVAL) return -EIO;
            struct proc_regioninfo tail = {0};
            errno = 0;
            int n = proc_pidinfo(pid, PROC_PIDREGIONINFO, address, &tail, sizeof tail);
            return n <= 0 && errno == EINVAL ? 0 : -EIO;
        }
        if (bytes != sizeof region) return -EIO;
        struct proc_regioninfo *r = &region.prp_prinfo;
        uint64_t next = r->pri_address + r->pri_size;
        if (next <= address || next <= r->pri_address) return -EOVERFLOW;
        address = next;
        // A writer may have unmapped, leaving only a read-only alias, or
        // used mprotect. Do not filter on current or maximum permissions.
        int err = collect(out, &region.prp_vip.vip_vi.vi_stat);
        if (err) return err;
    }
    return -EOVERFLOW;
}

int fixture_objects(int pid, uint64_t start, uint32_t dev, uint64_t *ids, int capacity) {
    if (!start || fixture_start(pid) != start) return -ESRCH;
    if (!dev || !ids || capacity <= 0) return -EINVAL;
    struct objects out = {dev, ids, 0, capacity};
    int err = descriptors(pid, &out);
    if (!err) err = mappings(pid, &out);
    if (fixture_start(pid) != start) return -ESRCH;
    return err ? err : out.count;
}

int event_uuid(dev_t device, char *out) {
    CFUUIDRef uuid = FSEventsCopyUUIDForDevice(device);
    if (!uuid) return 0;
    CFStringRef value = CFUUIDCreateString(NULL, uuid);
    CFRelease(uuid);
    if (!value) return 0;
    int ok = CFStringGetCString(value, out, 37, kCFStringEncodingASCII);
    CFRelease(value);
    return ok;
}

uint64_t device_boundary(dev_t device) {
    // Same Unix-second device lookup used by fsevents.DataEventID.
    return FSEventsGetLastEventIdForDeviceBeforeTime(device, (CFAbsoluteTime)time(NULL));
}

struct anchor {
    const char *name;
    _Atomic uint64_t id;
    int unsafe;
};

static void observe(ConstFSEventStreamRef stream, void *ctx, size_t count, void *paths,
                    const FSEventStreamEventFlags flags[], const FSEventStreamEventId ids[]) {
    (void)stream;
    struct anchor *a = ctx;
    for (size_t i = 0; i < count; i++) {
        if (flags[i] & (kFSEventStreamEventFlagUserDropped | kFSEventStreamEventFlagKernelDropped |
                        kFSEventStreamEventFlagEventIdsWrapped | kFSEventStreamEventFlagRootChanged))
            a->unsafe = 1;
        const char *path = ((const char *const *)paths)[i];
        if (!path || (flags[i] & kFSEventStreamEventFlagHistoryDone)) continue;
        const char *slash = strrchr(path, '/');
        if (!strcmp(slash ? slash + 1 : path, a->name)) a->id = ids[i];
    }
}

static void barrier(void *ctx) { (void)ctx; }

// The random, exclusive marker is a sibling of the archive selection.
// Use an observed device event to separate fixture creation from mutations.
uint64_t fixture_anchor(dev_t device, const char *path) {
    const char *name = strrchr(path, '/');
    if (!name || !name[1]) return 0;
    struct anchor a = {name + 1, 0, 0};
    FSEventStreamContext context = {0, &a, NULL, NULL, NULL};
    const void *roots[] = {CFSTR("")};
    CFArrayRef paths = CFArrayCreate(NULL, roots, 1, &kCFTypeArrayCallBacks);
    if (!paths) return 0;
    FSEventStreamRef stream = FSEventStreamCreateRelativeToDevice(
        NULL, observe, &context, device, paths, kFSEventStreamEventIdSinceNow, 0.05,
        kFSEventStreamCreateFlagFileEvents | kFSEventStreamCreateFlagFullHistory |
        kFSEventStreamCreateFlagWatchRoot | kFSEventStreamCreateFlagNoDefer);
    CFRelease(paths);
    if (!stream) return 0;
    dispatch_queue_t queue = dispatch_queue_create("restic.fixture.anchor", DISPATCH_QUEUE_SERIAL);
    if (!queue) {
        FSEventStreamRelease(stream);
        return 0;
    }
    FSEventStreamSetDispatchQueue(stream, queue);
    int ok = 0;
    if (FSEventStreamStart(stream)) {
        usleep(300000);
        int fd = open(path, O_WRONLY | O_CREAT | O_EXCL | O_CLOEXEC, 0600);
        if (fd >= 0) {
            ok = write(fd, "x", 1) == 1;
            if (close(fd)) ok = 0;
        }
        for (int n = 0; ok && !a.id && n < 20; n++) {
            usleep(150000);
            FSEventStreamFlushSync(stream);
        }
        FSEventStreamStop(stream);
    }
    FSEventStreamInvalidate(stream);
    dispatch_sync_f(queue, NULL, barrier);
    FSEventStreamRelease(stream);
    dispatch_release(queue);
    return ok && !a.unsafe ? a.id : 0;
}
