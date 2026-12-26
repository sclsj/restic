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
    builds=[("integrated",binary)]
    if test=="TestNativeTimedPair" and os.environ["SCENARIO"] in ("short","long"):
        builds.insert(0,("previous",runner/"before.test"))
        if iteration%2:
            builds.reverse()
    for label,executable in builds:
        print("BUILD",label,phase,flush=True)
        subprocess.run([executable,"-test.run","^"+test+"$","-test.timeout","340m","-test.v"],env=env,check=True)

def pair(phase,a,b,archive=True,sparse=False):
    global iteration
    guard()
    assert a["SnapshotXID"]<b["SnapshotXID"]
    print("PAIR",phase,"archive",archive,"free_GiB",round(shutil.disk_usage(".").free/GiB,2),flush=True)
    assert a["SnapshotUUID"] in inventory() and b["SnapshotUUID"] in inventory()
    print("PINNED",phase,"verified",len(pins),flush=True)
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
