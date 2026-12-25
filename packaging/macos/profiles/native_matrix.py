"""Time the native APFS enumerator and, where requested, real matched archive runs."""
import ctypes
import hashlib
import json
import os
from pathlib import Path
import plistlib
import random
import re
import shutil
import subprocess
import sys
import tempfile
import time

if not (__debug__ and sys.platform=="darwin" and os.geteuid()==0 and os.getenv("GITHUB_ACTIONS")=="true" and os.getenv("RESTIC_EPHEMERAL_MAC")=="1"):
    raise SystemExit("restricted to disposable hosted Macs")
runner=Path(os.environ["RUNNER_TEMP"])
binary=runner/"native.test"
out=runner/"native-results"
out.mkdir(exist_ok=True)
GiB=1<<30
MiB=1<<20
libc=ctypes.CDLL(None,use_errno=True)
iteration=0
import atexit
import secrets
import signal
mounts=Path(tempfile.mkdtemp(prefix="matrix-pins-",dir="/private/tmp"))
pins={}
daemon=None
sock=None
cs=ctypes.CDLL('/System/Library/Frameworks/CoreServices.framework/CoreServices')
cs.FSEventsGetCurrentEventId.restype=ctypes.c_uint64
boundary=cs.FSEventsGetLastEventIdForDeviceBeforeTime
boundary.restype=ctypes.c_uint64
boundary.argtypes=[ctypes.c_int,ctypes.c_double]
probe=ctypes.CDLL(str(runner/"mapping.dylib"))
probe.anchor.argtypes=[ctypes.c_char_p]
probe.anchor.restype=ctypes.c_uint64

def release(uid):
    if uid in pins:
        fd,path=pins.pop(uid)
        os.close(fd)
        subprocess.run(["/sbin/umount",str(path)],check=True)
        path.rmdir()

@atexit.register
def finish():
    if daemon is not None and daemon.poll() is None:
        daemon.terminate()
        daemon.wait(timeout=30)
    for uid in list(pins):
        release(uid)

def history():
    global daemon,sock
    if daemon is None:
        sock=Path.cwd()/"live.sock"
        cli=runner/"matrix-cli"
        with (out/"live.log").open("w") as log:
            daemon=subprocess.Popen([cli,"fseventsd","--watch",Path.cwd()/"src","--socket",sock,"--journal",Path.cwd()/"events.wal","--latency","100ms"],stdout=log,stderr=subprocess.STDOUT)
        for _ in range(160):
            if daemon.poll() is not None:raise RuntimeError("test daemon ended")
            if sock.exists() and "history_done=true" in subprocess.check_output([cli,"fseventsd","status","--socket",sock],text=True):break
            time.sleep(.25)
        else:raise RuntimeError("test daemon unavailable")
        marker=probe.anchor(("marker-"+secrets.token_hex(8)).encode())
        assert marker
        for batch in range(7):
            d=Path("age")/str(batch)
            d.mkdir(parents=True)
            for j in range(9000):
                (d/f"{j:05d}-unrelated-synthetic-history").touch()
            time.sleep(2)
            if batch>=1 and boundary(os.stat(".").st_dev,int(time.time()))>marker:break
        print("HISTORY_SETUP marker",marker,"separated",boundary(os.stat(".").st_dev,int(time.time()))>marker,flush=True)
    return str(cs.FSEventsGetCurrentEventId()),str(boundary(os.stat(".").st_dev,int(time.time())))

def guard():
    if shutil.disk_usage(".").free<8*GiB:
        raise RuntimeError("less than 8 GiB free on disposable runner")

def inventory():
    raw=subprocess.check_output(["/usr/sbin/diskutil","apfs","listSnapshots","-plist","/System/Volumes/Data"])
    return {x["SnapshotUUID"]:x for x in plistlib.loads(raw)["Snapshots"]}

def snapshot():
    guard()
    assert os.stat(".").st_dev==os.stat("/System/Volumes/Data").st_dev
    host,base=history()
    started=int(time.time())
    before=inventory()
    start=time.monotonic()
    subprocess.run(["/usr/bin/tmutil","localsnapshot"],check=True)
    after=inventory()
    uid,=after.keys()-before.keys()
    print("SNAPSHOT",after[uid]["SnapshotXID"],"seconds",round(time.monotonic()-start,3),flush=True)
    item=after[uid]
    item["started"]=started
    item["host"]=host
    item["base"]=base
    stamp=item["SnapshotName"].removeprefix("com.apple.TimeMachine.").removesuffix(".local")
    assert re.fullmatch(r"[0-9-]+",stamp)
    mount=mounts/("snap-"+stamp+"-"+uid.upper())
    mount.mkdir(mode=0o700)
    subprocess.run(["/sbin/mount_apfs","-s",item["SnapshotName"],"-o","ro,nobrowse","/System/Volumes/Data",mount],check=True)
    pins[uid]=(os.open(mount,os.O_RDONLY|os.O_DIRECTORY|os.O_NOFOLLOW),mount)
    assert uid in inventory()
    time.sleep(1.1)
    return item

def invoke(test,phase,**kwargs):
    env=dict(os.environ,NATIVE_PHASE=phase,**kwargs)
    subprocess.run([binary,"-test.run","^"+test+"$","-test.timeout","340m","-test.v"],env=env,check=True)


# Diagnostic only: measure whether bulk generations agree with per-path queries.
def bulk_generation_probe(b):
    exe=runner/"bulk-generation"
    if not exe.exists():
        code=runner/"bulk-generation.c"
        code.write_text("#include <sys/attr.h>\n#include <sys/stat.h>\n#include <sys/types.h>\n#include <fcntl.h>\n#include <unistd.h>\n#include <dirent.h>\n#include <stdint.h>\n#include <stdio.h>\n#include <stdlib.h>\n#include <string.h>\n#include <errno.h>\n#include <time.h>\n#include <stddef.h>\ntypedef struct __attribute__((packed,aligned(4))) {\n    uint32_t length;\n    attribute_set_t returned;\n    dev_t device;\n    uint32_t generation;\n    uint64_t inode;\n} individual;\ntypedef struct __attribute__((packed,aligned(4))) {\n    uint32_t length;\n    attribute_set_t returned;\n    attrreference_t name;\n    dev_t device;\n    uint32_t generation;\n    uint64_t inode;\n} bulkrow;\nstatic uint64_t direct_ns, bulk_ns, files, matched, failures, zeros, mismatches, directories, bulk_calls;\nstatic uint64_t ns(void) {struct timespec t; clock_gettime(CLOCK_MONOTONIC,&t);return (uint64_t)t.tv_sec*1000000000+t.tv_nsec;}\nstatic const uint32_t common=ATTR_CMN_RETURNED_ATTRS|ATTR_CMN_DEVID|ATTR_CMN_GEN_COUNT|ATTR_CMN_FILEID;\nstatic int check(const char *root, const char *name, bulkrow *b) {\n    char *path=NULL; if (asprintf(&path,\"%s/%s\",root,name)<0) return -1;\n    struct stat st;\n    if (lstat(path,&st) != 0) {free(path);return -1;}\n    if (S_ISDIR(st.st_mode)) {free(path);return 1;}\n    if (!S_ISREG(st.st_mode)) {free(path);return 0;}\n    struct attrlist a={0};\n    individual i={0};\n    a.bitmapcount=ATTR_BIT_MAP_COUNT; a.commonattr=common;\n    uint64_t start=ns();\n    int e=getattrlist(path,&a,&i,sizeof(i),FSOPT_NOFOLLOW_ANY|FSOPT_NOFOLLOW|FSOPT_ATTR_CMN_EXTENDED);\n    direct_ns+=ns()-start;\n    files++;\n    if ((b->returned.commonattr&common)!=common) {failures++;free(path);return 0;}\n    if (!e && i.length==sizeof(i) && (i.returned.commonattr&common)==common &&\n        i.device==st.st_dev && i.inode==st.st_ino) {\n        if (b->device!=i.device || b->inode!=i.inode || b->generation!=i.generation) {\n            if(mismatches<10) fprintf(stderr,\"BULK_DIVERGENCE %s direct=%u bulk=%u\\n\",path,i.generation,b->generation);\n            mismatches++;\n        } else {matched++; if (!i.generation) zeros++;}\n    } else {failures++;}\n    free(path); return 0;\n}\nstatic int walk(const char *root) {\n    int fd=open(root,O_RDONLY|O_DIRECTORY|O_NOFOLLOW);\n    if(fd<0) return -1;\n    directories++;\n    struct attrlist a={0};\n    a.bitmapcount=ATTR_BIT_MAP_COUNT; a.commonattr=common|ATTR_CMN_NAME;\n    const size_t capacity=256*1024;\n    char *buf=malloc(capacity);\n    if(!buf){close(fd);return -1;}\n    int result=0;\n    for(;;){\n        uint64_t start=ns();\n        int n=getattrlistbulk(fd,&a,buf,capacity,FSOPT_ATTR_CMN_EXTENDED|FSOPT_PACK_INVAL_ATTRS);\n        bulk_ns+=ns()-start;bulk_calls++;\n        if(n<0){fprintf(stderr,\"BULK_UNAVAILABLE errno=%d\\n\",errno);result=-1;break;}\n        if(!n)break;\n        size_t off=0;\n        for(int j=0;j<n;j++){\n            if(off+sizeof(bulkrow)>capacity){result=-1;break;}\n            bulkrow row;memcpy(&row,buf+off,sizeof(row));\n            if(row.length<sizeof(row)||row.length>capacity-off||!(row.returned.commonattr&ATTR_CMN_NAME)){result=-1;break;}\n            // The attrreference offset is relative to the attrreference itself.\n            int64_t offset=(int64_t)offsetof(bulkrow,name)+row.name.attr_dataoffset;\n            if(offset<sizeof(row)||offset>row.length||row.name.attr_length==0||row.name.attr_length>row.length-offset){result=-1;break;}\n            char *name=buf+off+offset;\n            if(name[row.name.attr_length-1]!=0||strchr(name,'/')||!strcmp(name,\".\")||!strcmp(name,\"..\")||strlen(name)+1!=row.name.attr_length){result=-1;break;}\n            int k=check(root,name,&row);\n            if(k==1){char *sub=NULL;if(asprintf(&sub,\"%s/%s\",root,name)<0){result=-1;break;}if(walk(sub)<0)result=-1;free(sub);}\n            else if(k<0)result=-1;\n            if(result<0)break;\n            off+=row.length;\n        }\n        if(result<0)break;\n    }\n    free(buf);close(fd);return result;\n}\nint main(int argc,char **argv){\n    if(argc!=2)return 2;\n    int status=walk(argv[1]);\n    printf(\"BULK_GENERATION status=%d files=%llu match=%llu zero=%llu unavailable=%llu mismatch=%llu dirs=%llu bulk_calls=%llu direct_ms=%.3f bulk_ms=%.3f\\n\",status,(unsigned long long)files,(unsigned long long)matched,(unsigned long long)zeros,(unsigned long long)failures,(unsigned long long)mismatches,(unsigned long long)directories,(unsigned long long)bulk_calls,direct_ns/1e6,bulk_ns/1e6);\n    // This is a diagnostic only, never a reuse certificate. A negative finding is useful.\n    return 0;\n}\n")
        subprocess.run(["clang","-Wall","-O2",str(code),"-o",str(exe)],check=True)
    live=Path.cwd()/"src"
    snap=pins[b["SnapshotUUID"]][1]/str(live).lstrip("/")
    for label,root in [("live",live),("frozen",snap)]:
        print("BULK_VIEW",label,flush=True)
        subprocess.run([exe,root],check=True)


# Independent directory-FD relative metadata experiment. No reuse decisions change.
def relative_generation_probe(b):
    exe=runner/"relative-generation"
    if not exe.exists():
        code=runner/"relative-generation.c"
        code.write_text("#include <sys/attr.h>\n#include <sys/stat.h>\n#include <fcntl.h>\n#include <unistd.h>\n#include <dirent.h>\n#include <stdint.h>\n#include <stdio.h>\n#include <stdlib.h>\n#include <string.h>\n#include <errno.h>\n#include <time.h>\n#include <dlfcn.h>\ntypedef struct __attribute__((packed,aligned(4))) {\n    uint32_t length;\n    attribute_set_t returned;\n    dev_t device;\n    uint32_t generation;\n    uint64_t inode;\n} sample;\ntypedef int (*atcall)(int,const char *,struct attrlist *,void *,size_t,unsigned long);\nstatic atcall relative;\nstatic uint64_t files,dirs,match,zero,missing,mismatch,unsafe,symlinks,abs_ns,at_ns;\nstatic const uint32_t common=ATTR_CMN_RETURNED_ATTRS|ATTR_CMN_DEVID|ATTR_CMN_GEN_COUNT|ATTR_CMN_FILEID;\nstatic uint64_t ns(void){struct timespec t;clock_gettime(CLOCK_MONOTONIC,&t);return (uint64_t)t.tv_sec*1000000000+t.tv_nsec;}\nstatic int valid(sample *x,struct stat *st,int e){return !e&&x->length==sizeof(*x)&&(x->returned.commonattr&common)==common&&x->device==st->st_dev&&x->inode==st->st_ino;}\nstatic int sameid(struct stat *a,struct stat *b){return a->st_dev==b->st_dev&&a->st_ino==b->st_ino&&(a->st_mode&S_IFMT)==(b->st_mode&S_IFMT);}\nstatic int absquery(const char *path,sample *x) {\n    struct attrlist a={0};a.bitmapcount=ATTR_BIT_MAP_COUNT;a.commonattr=common;\n    uint64_t t=ns();int e=getattrlist(path,&a,x,sizeof(*x),FSOPT_NOFOLLOW_ANY|FSOPT_NOFOLLOW|FSOPT_ATTR_CMN_EXTENDED);abs_ns+=ns()-t;return e;\n}\nstatic int atquery(int fd,const char *name,sample *x) {\n    struct attrlist a={0};a.bitmapcount=ATTR_BIT_MAP_COUNT;a.commonattr=common;\n    uint64_t t=ns();int e=relative(fd,name,&a,x,sizeof(*x),FSOPT_NOFOLLOW_ANY|FSOPT_NOFOLLOW|FSOPT_ATTR_CMN_EXTENDED);at_ns+=ns()-t;return e;\n}\nstatic void scan(int fd,const char *root,dev_t device) {\n    struct stat parent,absolute;\n    if(fstat(fd,&parent)||lstat(root,&absolute)||!sameid(&parent,&absolute)||parent.st_dev!=device){unsafe++;close(fd);return;}\n    DIR *directory=fdopendir(fd);if(!directory){unsafe++;close(fd);return;}\n    dirs++;\n    struct dirent *e;\n    while(1){\n        errno=0;e=readdir(directory);if(!e){if(errno)unsafe++;break;}\n        if(!strcmp(e->d_name,\".\")||!strcmp(e->d_name,\"..\"))continue;\n        struct stat st,stabs;\n        if(fstatat(fd,e->d_name,&st,AT_SYMLINK_NOFOLLOW)){unsafe++;continue;}\n        char *path=NULL;if(asprintf(&path,\"%s/%s\",root,e->d_name)<0){unsafe++;continue;}\n        if(lstat(path,&stabs)||!sameid(&st,&stabs)||st.st_dev!=device){unsafe++;free(path);continue;}\n        if(S_ISDIR(st.st_mode)){\n            int child=openat(fd,e->d_name,O_RDONLY|O_DIRECTORY|O_NOFOLLOW);\n            if(child<0)unsafe++;else scan(child,path,device);\n        }else if(S_ISREG(st.st_mode)||S_ISLNK(st.st_mode)){\n            if(S_ISLNK(st.st_mode))symlinks++;else files++;\n            sample x={0},y={0};int ex,ey;\n            // Alternate call order so warming the kernel's lookup cache does not uniformly favor a variant.\n            if((files+symlinks)&1){ex=absquery(path,&x);ey=atquery(fd,e->d_name,&y);}\n            else{ey=atquery(fd,e->d_name,&y);ex=absquery(path,&x);}\n            struct stat after,afterabs;\n            if(fstatat(fd,e->d_name,&after,AT_SYMLINK_NOFOLLOW)||lstat(path,&afterabs)||!sameid(&after,&st)||!sameid(&after,&afterabs)){unsafe++;free(path);continue;}\n            int vx=valid(&x,&st,ex),vy=valid(&y,&st,ey);\n            if(vx!=vy || (vx&&(x.generation!=y.generation))){\n                if(mismatch<10)fprintf(stderr,\"FD_DIVERGENCE %s absolute_valid=%d relative_valid=%d absolute=%u relative=%u\\n\",path,vx,vy,x.generation,y.generation);\n                mismatch++;\n            }else if(!vx)missing++;\n            else{match++;if(!x.generation)zero++;}\n        }\n        free(path);\n    }\n    closedir(directory);\n}\nint main(int argc,char **argv){\n    if(argc!=2)return 2;\n    relative=(atcall)dlsym(RTLD_DEFAULT,\"getattrlistat\");\n    if(!relative){puts(\"FD_GENERATION supported=0\");return 0;}\n    int fd=open(argv[1],O_RDONLY|O_DIRECTORY|O_NOFOLLOW);struct stat st;\n    if(fd<0||fstat(fd,&st)){perror(\"root\");if(fd>=0)close(fd);return 2;}\n    uint64_t start=ns();scan(fd,argv[1],st.st_dev);\n    printf(\"FD_GENERATION supported=1 files=%llu symlinks=%llu directories=%llu matched=%llu zero=%llu unavailable=%llu mismatch=%llu unsafe=%llu absolute_ms=%.3f relative_ms=%.3f wall_ms=%.3f\\n\",\n       (unsigned long long)files,(unsigned long long)symlinks,(unsigned long long)dirs,(unsigned long long)match,(unsigned long long)zero,(unsigned long long)missing,(unsigned long long)mismatch,(unsigned long long)unsafe,abs_ns/1e6,at_ns/1e6,(ns()-start)/1e6);\n    // Diagnostic only: no result modifies any reuse decision.\n    return 0;\n}\n")
        subprocess.run(["clang","-Wall","-O2",str(code),"-o",str(exe)],check=True)
    live=Path.cwd()/"src"
    snap=pins[b["SnapshotUUID"]][1]/str(live).lstrip("/")
    for label,root in [("live",live),("frozen",snap)]:
        print("FD_VIEW",label,flush=True)
        subprocess.run([exe,root],check=True)

def pair(phase,a,b,archive=True,sparse=False):
    global iteration
    guard()
    assert a["SnapshotXID"]<b["SnapshotXID"]
    print("PAIR",phase,"archive",archive,"free_GiB",round(shutil.disk_usage(".").free/GiB,2),flush=True)
    assert a["SnapshotUUID"] in inventory() and b["SnapshotUUID"] in inventory()
    print("PINNED",phase,"verified",len(pins),flush=True)
    if os.environ.get("BULK_GENERATION_PROBE")=="1":
        bulk_generation_probe(b)
        relative_generation_probe(b)
    invoke("TestNativeTimedPair",phase,OLD_STARTED=str(a["started"]),NEW_BOUND=str(b["base"]),MATRIX_MOUNTS=str(mounts),MATRIX_SOCKET=str(sock),HOST_ID=a["host"],BASELINE=a["base"],OLD_NAME=a["SnapshotName"],OLD_UUID=a["SnapshotUUID"],NEW_NAME=b["SnapshotName"],NEW_UUID=b["SnapshotUUID"],NATIVE_CALIBRATE=str(int(archive)),NATIVE_WALK_FIRST=str(iteration%2),NATIVE_SPARSE=str(int(sparse)))
    if phase.startswith(("locality-","mixed-","2tib-")):release(a["SnapshotUUID"])
    iteration+=1
    guard()

def locality():
    def leaf(d):
        return Path(f"src/g{d//10:02d}/project-{d:02d}")
    def item(d,j):
        return leaf(d)/f"item-{j:03d}"
    def content(v,d,j):
        return hashlib.sha256(f"{v}:{d}:{j}".encode()).digest()
    for d in range(100):
        leaf(d).mkdir(parents=True)
        for j in range(100):
            item(d,j).write_bytes(content("initial",d,j))
    a=snapshot()
    for phase,n,width in [
            ("fill",0,0),("validate",0,0),("warm",0,0),("one",1,1),
            ("ten-local",1,10),("ten-scattered",10,1),("hundred-local",1,100),("hundred-scattered",100,1),
            ("thousand-local",10,100),("thousand-scattered",100,10),("permissions",100,1),("false-positives",100,1),
            ("atomic",10,10),("half",100,50),("rewrite-all",100,100),("swap-trees",2,0),("settled",0,0)]:
        for i in range(n):
            d=i*(100//n)
            for j in range(width):
                p=item(d,j)
                if phase=="permissions":os.chmod(p,0o640)
                elif phase=="false-positives":pass
                elif phase=="atomic":
                    st=p.stat()
                    tmp=p.with_suffix(".tmp")
                    tmp.write_bytes(hashlib.sha256(("atomic:"+str(p)).encode()).digest())
                    os.chmod(tmp,st.st_mode&0o777)
                    os.utime(tmp,ns=(st.st_mtime_ns,st.st_mtime_ns))
                    os.replace(tmp,p)
                else:p.write_bytes(content(phase,d,j))
        if phase=="swap-trees":
            leaf(0).rename("holding")
            leaf(50).rename(leaf(0))
            os.rename("holding",leaf(50))
        b=snapshot()
        pair("locality-"+phase,a,b)
        a=b

def mixed():
    invoke("TestNativeMixedStep","initial")
    a=snapshot()
    for phase in ["noop","byte","append","holes","churn","fragment","steady"]:
        invoke("TestNativeMixedStep",phase)
        b=snapshot()
        pair("mixed-"+phase,a,b)
        a=b

def growth(which):
    invoke("TestNativeGrowthStep","initial",NATIVE_GROWTH=which)
    a=snapshot()
    for phase in ["extend","rewrite-grow"]:
        invoke("TestNativeGrowthStep",phase,NATIVE_GROWTH=which)
        b=snapshot()
        pair("growth-"+which+"-"+phase,a,b)
        pair("growth-"+which+"-"+phase+"-warm",b,snapshot())

def sparse():
    invoke("TestNativeSparseStep","initial")
    a=snapshot()
    for phase in ["rewrite","noop","populate","validate","warm"]:
        if phase=="rewrite":
            invoke("TestNativeSparseStep",phase)
        b=snapshot()
        pair("2tib-"+phase,a,b,sparse=True)
        a=b

def measured(variant,seed,mutate,short):
    seed()
    a=snapshot()
    pair(variant+"-quiet",a,snapshot())
    mutate(False)
    if short:
        pair(variant+"-without-wide",a,snapshot())
        mutate(True)
    b=snapshot()
    pair(variant+"-first",a,b)
    pair(variant+"-warm",b,snapshot())

def full(variant,mutate,validate):
    a=snapshot()
    mutate()
    validate()
    b=snapshot()
    if os.getenv("SCENARIO","").endswith("-warm"):
        release(a["SnapshotUUID"])
        pair("volume-"+variant+"-warm",b,snapshot(),False)
    else:
        pair("volume-"+variant,a,b,False)

def legacy(case):
    from native_legacy import run
    run(case,pair,snapshot,guard,out)

def scale(count,paced):
    srcfile=Path(__file__).resolve().parents[1]/"test-incremental-scale.py"
    env=dict(os.environ,SCALE_PACED="1" if paced else "0")
    def run(stage):
        subprocess.run([sys.executable,"-u",srcfile,binary,out,str(count),stage],env=env,check=True)
    run("generate")
    os.chdir(json.loads((runner/"fixture.json").read_text())["root"])
    a=snapshot()
    run("native-mutate")
    pair("scale-"+str(count)+("-paced" if paced else ""),a,snapshot(),count<=500000)

if __name__=="__main__":
    name=sys.argv[1]
    os.umask(0o077)
    os.chdir(tempfile.mkdtemp(prefix="nativecase-",dir="/private/tmp"))
    if name.startswith(("mutation","writers")):
        from mutations import run
        run(name,snapshot,pair,probe,out)
    elif name=="locality":locality()
    elif name=="mixed":mixed()
    elif name=="2tib":sparse()
    elif name.startswith("growth-"):growth(name[7:])
    elif name.startswith("legacy-"):legacy(name[7:])
    elif name.startswith("scale-"):scale(int(name.split("-")[1]),name.endswith("paced"))
    elif name=="smoke":
        Path("src/keep").mkdir(parents=True)
        Path("src/keep/unchanged").write_bytes(b"same")
        Path("src/file").write_bytes(b"A")
        os.link("src/file","src/second")
        a=snapshot()
        Path("src/file").write_bytes(b"B")
        pair(name,a,snapshot())
    else:raise ValueError(name)
