// Hosted tests only. Restrict collection to this process and its direct fixture children.
#include <CoreServices/CoreServices.h>
#include <dispatch/dispatch.h>
#include <libproc.h>
#include <sys/proc_info.h>
#include <sys/attr.h>
#include <sys/stat.h>
#include <mach/vm_prot.h>
#include <fcntl.h>
#include <errno.h>
#include <stdint.h>
#include <stdio.h>
#include <unistd.h>
#include <string.h>
#include <stdatomic.h>

uint64_t fixture_start(int pid) {
    struct proc_bsdinfo b = {0};
    if (pid <= 1 || proc_pidinfo(pid, PROC_PIDTBSDINFO, 0, &b, sizeof(b)) != sizeof(b)) return 0;
    if (pid != getpid() && b.pbi_ppid != getpid()) return 0;
    return (uint64_t)b.pbi_start_tvsec * 1000000 + b.pbi_start_tvusec;
}

uint32_t generation(const char *p);
static int maximum_mode;
static int region_flavor=PROC_PIDREGIONPATHINFO;
// Query 22 returns EINVAL both at the end and on some vnode lookup failures.
// Mode 2 resumes from that exact address with the ordinary VM iterator.
static int check_tail, fault_at=-1, fault_errno, tails, tail_rows, tail_files;
void region_query(int mode) {
    region_flavor=mode ? 22 : PROC_PIDREGIONPATHINFO;
    check_tail=mode==2;
}
void inject_region_error(int row, int code) { fault_at=row; fault_errno=code; }
void report_tails(void) {
    printf("MODE tails=%d extra_rows=%d extra_files=%d\n",tails,tail_rows,tail_files);
    fflush(stdout);
    tails=tail_rows=tail_files=0;
}
static int examined, ignored, unknown, zeros;
void map_counters(void) {
    printf("MODE policy=%d checked=%d nonzero=%d unknown=%d zeros=%d\n",maximum_mode,examined,ignored,unknown,zeros);
    fflush(stdout);
    examined=ignored=unknown=zeros=0;
}
void use_maximum(int enabled) { maximum_mode = enabled; }

static int read_regions(int pid, uint32_t dev, uint64_t *ids, int capacity) {
    int count = 0;
    uint64_t address = 0;
    int flavor=region_flavor;
    int checking=0;
    for (int i = 0; i < 65536; ++i) {
        struct proc_regionwithpathinfo region = {0};
        errno = 0;
        int size;
        if (i == fault_at) {
            errno=fault_errno;
            size=0;
            fault_at=-1;
        } else {
            size=proc_pidinfo(pid,flavor,address,&region,sizeof(region));
        }
        if (size <= 0) {
            if (errno != EINVAL) return errno ? -errno : -EIO;
            if (check_tail && flavor == 22) {
                flavor=PROC_PIDREGIONPATHINFO;
                checking=1;
                tails++;
                continue;
            }
            return address ? count : -EIO;
        }
        if (checking) tail_rows++;
        if (size != sizeof(region)) return -EIO;
        struct proc_regioninfo info = region.prp_prinfo;
        uint64_t next = info.pri_address + info.pri_size;
        if (!info.pri_size || next <= address) return -EOVERFLOW;
        address = next;
        const struct vinfo_stat *s = &region.prp_vip.vip_vi.vi_stat;
        if (flavor == 22 && (!s->vst_ino || !s->vst_mode)) return -EIO;
        if ((uint32_t)s->vst_dev == dev && s->vst_ino && S_ISREG(s->vst_mode)) {
            if (checking) tail_files++;
            int writable = (info.pri_protection | (maximum_mode == 1 ? info.pri_max_protection : 0)) & VM_PROT_WRITE;
            if (!writable && maximum_mode < 2) continue;
            if (!writable && maximum_mode == 3) {
                examined++;
                const char *p = region.prp_vip.vip_path;
                struct stat a,b;
                if (p[0] == '/' && memchr(p,0,sizeof(region.prp_vip.vip_path)) && !lstat(p,&a) && S_ISREG(a.st_mode) && (uint32_t)a.st_dev == dev && a.st_ino == s->vst_ino) {
                    uint32_t value = generation(p);
                    if (!lstat(p,&b) && b.st_dev == a.st_dev && b.st_ino == a.st_ino && value) {
                        ignored++;
                        continue;
                    }
                    zeros++;
                } else {
                    unknown++;
                }
            }
            if (count >= capacity) return -ENOSPC;
            ids[count++] = s->vst_ino;
        }
    }
    return -EOVERFLOW;
}

uint32_t generation(const char *p) {
    struct attrlist a = {0};
    struct __attribute__((packed,aligned(4))) { uint32_t length; attribute_set_t returned; uint32_t value; } b = {0};
    a.bitmapcount = ATTR_BIT_MAP_COUNT;
    a.commonattr = ATTR_CMN_RETURNED_ATTRS | ATTR_CMN_GEN_COUNT;
    if (getattrlist(p, &a, &b, sizeof(b), FSOPT_NOFOLLOW | FSOPT_ATTR_CMN_EXTENDED) != 0 || b.length != sizeof(b) || !(b.returned.commonattr & ATTR_CMN_GEN_COUNT)) return 0;
    return b.value;
}

static _Atomic uint64_t watermark;
static char marker[1024];
static void callback(ConstFSEventStreamRef stream,void *ctx,size_t n,void *vp,const FSEventStreamEventFlags flags[],const FSEventStreamEventId ids[]) {
    char **paths=vp;
    for (size_t i=0;i<n;i++) {
        if (paths[i] && strstr(paths[i],marker)) watermark=ids[i];
    }
}

// Capture a device-relative event immediately before A, after all fixture creation.
uint64_t anchor(const char *filename) {
    struct stat st;
    if (stat(".", &st) || strlen(filename)>=sizeof(marker)) return 0;
    strcpy(marker,filename);
    watermark=0;
    const void *v[]={CFSTR("")};
    CFArrayRef ar=CFArrayCreate(NULL,v,1,&kCFTypeArrayCallBacks);
    FSEventStreamRef s=FSEventStreamCreateRelativeToDevice(NULL,callback,NULL,st.st_dev,ar,kFSEventStreamEventIdSinceNow,0.05,kFSEventStreamCreateFlagFileEvents|kFSEventStreamCreateFlagWatchRoot|kFSEventStreamCreateFlagNoDefer|kFSEventStreamCreateFlagFullHistory);
    CFRelease(ar);
    if (!s) return 0;
    dispatch_queue_t queue=dispatch_queue_create("synthetic.anchor",DISPATCH_QUEUE_SERIAL);
    FSEventStreamSetDispatchQueue(s,queue);
    if (FSEventStreamStart(s)) {
        usleep(300000);
        int f=open(filename,O_CREAT|O_EXCL|O_WRONLY,0600);
        if (f>=0) { (void)write(f,"a",1); close(f); }
        for (int i=0;i<20 && !watermark;i++) {usleep(150000);FSEventStreamFlushSync(s);}
        FSEventStreamStop(s);
    }
    FSEventStreamInvalidate(s);
    FSEventStreamRelease(s);
    dispatch_release(queue);
    return watermark;
}

// Reject incomplete descriptor observations. Resolve aliases in the frozen view.
static int read_fds(int pid, uint32_t dev, uint64_t *ids, int capacity) {
    struct proc_fdinfo fds[2048];
    int size = proc_pidinfo(pid, PROC_PIDLISTFDS, 0, fds, sizeof(fds));
    if (size <= 0 || size >= sizeof(fds) || size % sizeof(fds[0])) return -EIO;
    int count = 0;
    for (int i = 0; i < size / sizeof(fds[0]); ++i) {
        if (fds[i].proc_fdtype != PROX_FDTYPE_VNODE) continue;
        struct vnode_fdinfo fd;
        if (proc_pidfdinfo(pid, fds[i].proc_fd, PROC_PIDFDVNODEINFO, &fd, sizeof(fd)) != sizeof(fd)) return -EIO;
        const struct vinfo_stat *s = &fd.pvi.vi_stat;
        if ((fd.pfi.fi_openflags & FWRITE) && (uint32_t)s->vst_dev == dev && s->vst_ino && S_ISREG(s->vst_mode)) {
            if (count >= capacity) return -ENOSPC;
            ids[count++] = s->vst_ino;
        }
    }
    return count;
}

int regions(uint32_t dev, uint64_t *ids, int capacity) {
    return read_regions(getpid(), dev, ids, capacity);
}
int writable_fds(uint32_t dev, uint64_t *ids, int capacity) {
    return read_fds(getpid(), dev, ids, capacity);
}
int child_objects(int pid, uint64_t start, int maps, uint32_t dev, uint64_t *ids, int capacity) {
    if (!start || fixture_start(pid) != start) return -ESRCH;
    int n = maps ? read_regions(pid, dev, ids, capacity) : read_fds(pid, dev, ids, capacity);
    return fixture_start(pid) == start ? n : -ESRCH;
}
