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
def guard():
    if shutil.disk_usage(".").free<8*GiB:
        raise RuntimeError("less than 8 GiB free on disposable runner")

def inventory():
    raw=subprocess.check_output(["/usr/sbin/diskutil","apfs","listSnapshots","-plist","/System/Volumes/Data"])
    return {x["SnapshotUUID"]:x for x in plistlib.loads(raw)["Snapshots"]}

def snapshot():
    guard()
    assert os.stat(".").st_dev==os.stat("/System/Volumes/Data").st_dev
    before=inventory()
    start=time.monotonic()
    subprocess.run(["/usr/bin/tmutil","localsnapshot"],check=True)
    after=inventory()
    uid,=after.keys()-before.keys()
    print("SNAPSHOT",after[uid]["SnapshotXID"],"seconds",round(time.monotonic()-start,3),flush=True)
    time.sleep(1.1)
    return after[uid]

def invoke(test,phase,**kwargs):
    env=dict(os.environ,NATIVE_PHASE=phase,**kwargs)
    subprocess.run([binary,"-test.run","^"+test+"$","-test.timeout","160m","-test.v"],env=env,check=True)

def pair(phase,a,b,archive=True,sparse=False):
    global iteration
    guard()
    assert a["SnapshotXID"]<b["SnapshotXID"]
    print("PAIR",phase,"archive",archive,"free_GiB",round(shutil.disk_usage(".").free/GiB,2),flush=True)
    invoke("TestNativeTimedPair",phase,OLD_NAME=a["SnapshotName"],OLD_UUID=a["SnapshotUUID"],NEW_NAME=b["SnapshotName"],NEW_UUID=b["SnapshotUUID"],NATIVE_CALIBRATE=str(int(archive)),NATIVE_WALK_FIRST=str(iteration%2),NATIVE_SPARSE=str(int(sparse)))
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
    pair("volume-"+variant,a,b,False)
    pair("volume-"+variant+"-warm",b,snapshot(),False)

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
    if name=="locality":locality()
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
