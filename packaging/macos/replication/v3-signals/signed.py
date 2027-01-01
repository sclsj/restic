"""Exercise one signed strategy and pinned controls on the same immutable source."""
import ctypes as c
import fcntl
import json
import mmap
import os
from pathlib import Path
import plistlib
import re
import shutil
import sqlite3
import struct
import subprocess as sp
import sys
import tempfile
import time

assert __debug__ and sys.platform == "darwin" and os.geteuid()==0
assert os.environ["GITHUB_ACTIONS"]=="true" and os.environ["RESTIC_EPHEMERAL_MAC"]=="1"
assert sp.check_output(["sw_vers","-buildVersion"]).strip() in (b"24H241",b"25G342")
arm=os.environ["ARM"]
assert arm in ("signed","paired")
paired=arm=="paired"
vol=Path("/System/Volumes/Data")
info=plistlib.loads(sp.check_output(["diskutil","info","-plist",vol]))
assert info["MountPoint"]==str(vol) and info["FilesystemType"]=="apfs"
work=Path(tempfile.mkdtemp(dir="/private/tmp",prefix="v3signal-"))
src=Path(tempfile.mkdtemp(dir="/Users/Shared",prefix="ResticSignal"))
rel=src.relative_to("/")
assert re.fullmatch("[a-zA-Z0-9_]+",src.name) and src.samefile(vol/rel)
signed=Path(os.environ["ROOT"])/"package/restic-macos"
control=Path(os.environ["RUNNER_TEMP"])/"control"
env=dict(PATH="/usr/bin:/bin:/usr/sbin:/sbin",HOME=str(work),RESTIC_PASSWORD="synthetic",GOMAXPROCS="4")
args=["backup","--use-fs-snapshot","--apfs-snapshot-volume",str(vol),"--one-file-system","--resume=false",
      "--apfs-clone-dedupe=false","--apfs-sparse=true","--no-scan","--storage-profile","none","--compression","auto",
      "--exclude-cloud-files=false","--exclude-tm-excluded=false","--fsevents-autostart=false"]
# Match exactly one ancestor component at each level with the Data pilot's
# complement patterns. No unrelated hosted data may enter the selection.
parent=vol
for part in rel.parts:
    assert re.fullmatch("[a-zA-Z0-9_]+",part)
    for i,ch in enumerate(part):
        if i:
            args+=["--exclude",str(parent/part[:i])]
        args+=["--exclude",str(parent/(part[:i]+"[^"+ch+"]*"))]
    args+=["--exclude",str(parent/(part+"?*"))]
    parent/=part
for name in ["Volumes","home","private/var/vm","private/var/run","private/var/tmp","private/tmp",".TemporaryItems"]:
    args+=["--exclude",str(vol/name)]

def cmd(repo,*argv,pin=None,bind=None):
    extra={} if pin is None else dict(PAIR_NAME=pin[0],PAIR_UUID=pin[1])
    if bind:
        extra.update(PAIR_RECORD="yes",PAIR_BASE=bind["id"],PAIR_TREE=bind["tree"])
    active="history" if pin else repo
    proc=sp.run([control if pin else signed,"-r",work/active,"--cache-dir",work/(active+"-cache"),*argv],
        env=dict(env,**extra),cwd=work,capture_output=True,text=True,timeout=900)
    if proc.returncode:
        print("FAILURE",repo,argv[0],proc.returncode,proc.stderr[-1000:])
    assert proc.returncode==0
    return proc.stdout+proc.stderr if argv[0]=="backup" else proc.stdout

def snapshots():
    return {r["SnapshotName"]:r["SnapshotUUID"] for r in
        plistlib.loads(sp.check_output(["diskutil","apfs","listSnapshots","-plist",vol])).get("Snapshots",[])}

def backup(repo,pin=None):
    before=snapshots()
    start=time.monotonic()
    options={"oracle":["--force"],"native":["--apfs-native-diff"],"walk":[],
             "history":["--apfs-indexed-replication" if paired else "--use-fsevents"]}
    log=cmd(repo,*args,*options[repo],vol,pin=pin)
    elapsed=time.monotonic()-start
    if pin:
        assert "PINNED_CONTROL "+pin[0]+" "+pin[1] in log
        mode="forced" if repo=="oracle" else repo
        if mode=="native":
            for line in log.splitlines():
                if "apfs [native]" in line or "full read required" in line:
                    print(line)
            assert "apfs [native]: full directory walk" in log and "full read required" not in log

    else:
        name=re.search(r"apfs: created local snapshot (\S+) on ",log)[1]
        uid=snapshots()[name]
        assert uid not in before.values()
        pin=(name,uid)
        mode=re.search(r"indexed mode=(\w+)",log)[1] if paired else re.search(r"fsevents \[([^\]]+)\]",log)[1]
        for line in log.splitlines():
            if line.startswith("indexed ") or "fsevents [" in line or "may have stale" in line:
                print(line)
    ident=re.search(r"snapshot ([a-f0-9]+) saved",log)[1]
    row,=[r for r in json.loads(cmd("history","snapshots","--json")) if r["id"].startswith(ident)]
    assert row["paths"]==[str(vol)]
    print("PUBLISHED",repo,mode,row["id"],row["tree"],pin[1],"elapsed",round(elapsed,3))
    return row,mode,pin

def restore(repo,row,stage):
    dest=work/(repo+"-"+stage)
    cmd(repo,"restore",row["id"],"--target",dest,"--verify")
    cur=dest/str(vol)[1:]
    for part in rel.parts:
        assert [p.name for p in cur.iterdir()]==[part]
        cur/=part
    return manifest(cur)

def manifest(p):
    paths={str(x.relative_to(p)):x.read_bytes() for x in p.rglob("*") if x.is_file()}
    assert 12<=len(paths)<=20
    return paths

def leaf(name):
    p=src/name/"data"
    p.parent.mkdir()
    p.write_bytes(b"A"*65536)
    return p

holes=[(0,4096),(4096,4096),(16384,16384),(32768,32768),(0,65536)]
targets=[leaf("hole"+str(i)) for i in range(len(holes))]
mapped=[]
for i in range(4):
    with leaf("map"+str(i)).open("r+b") as f:
        mapped.append(mmap.mmap(f.fileno(),0,trackfd=False))
    if i%2==0:
        mapped[-1][:]=b"H"*65536
        mapped[-1].flush()
quiet=leaf("quiet")
changed=leaf("changed")
held=leaf("held").open("r+b",buffering=0)
(src/"sqlite").mkdir()
db=sqlite3.connect(src/"sqlite/db")
assert db.execute("pragma journal_mode=wal").fetchone()[0]=="wal"
db.execute("pragma wal_autocheckpoint=0")
db.execute("create table t(k)")
db.commit()
cmd("history","init")
cs=c.CDLL("/System/Library/Frameworks/CoreServices.framework/CoreServices")
boundary=cs.FSEventsGetLastEventIdForDeviceBeforeTime
boundary.argtypes=[c.c_int,c.c_double]
boundary.restype=c.c_uint64
cs.FSEventsGetCurrentEventId.restype=c.c_uint64
marker=cs.FSEventsGetCurrentEventId()
for i in range(6):
    noise=work/("age"+str(i))
    noise.mkdir()
    for j in range(9000):
        (noise/f"{j:05d}-synthetic-device-history-padding").touch()
    time.sleep(2)
    lower=boundary(vol.stat().st_dev,int(time.time()))
    if i>=1 and marker<lower<(1<<64)-1:
        break
print("BOUNDARY",marker,lower)
assert 0<marker<lower<(1<<64)-1
seed,mode,a=backup("history")
assert mode==("seed" if paired else "full-scan-fallback")
initial=restore("history",seed,"seed")
assert initial==manifest(src)
if paired:
    binding=cmd("history",*args,"--apfs-native-diff","--parent",seed["id"],vol,pin=a,bind=seed)
    assert "BASELINE_BOUND "+seed["id"]+" "+a[1] in binding
    assert json.loads(cmd("history","snapshots","--json"))==[seed]
copies=["oracle","native","walk"] if paired else ["oracle"]
for name in copies:
    for suffix in ("","-cache"):
        shutil.copytree(work/("history"+suffix),work/(name+suffix))
for f,(offset,length) in zip(targets,holes):
    with f.open("r+b") as fd:
        fcntl.fcntl(fd,99,struct.pack("=IIqq",0,0,offset,length))
for m in mapped:
    m[5000:5004]=b"NEXT"
held.write(b"HELD")
db.execute("insert into t values(42)")
db.commit()
changed.write_bytes(b"B"*65536)
time.sleep(3)
row,mode,b=backup("history")
assert row["parent"]==seed["id"] and a[1]!=b[1]
if paired:
    assert mode=="selective"
else:
    assert mode=="disk-history"
# The absolute cache path is in the authenticated selection. Rotate clones
# through the original paths while the indexed process is no longer running.
def pinned_copy(name):
    saved=work/"published"
    saved.mkdir()
    for suffix in ("","-cache"):
        (work/("history"+suffix)).rename(saved/("history"+suffix))
        (work/(name+suffix)).rename(work/("history"+suffix))
    try:
        return backup(name,b)[0]
    finally:
        for suffix in ("","-cache"):
            (work/("history"+suffix)).rename(work/(name+suffix))
            (saved/("history"+suffix)).rename(work/("history"+suffix))
        saved.rmdir()
controls={k:pinned_copy(k) for k in copies}
oracle=controls["oracle"]
assert not oracle.get("parent")
dest=work/"frozen"
dest.mkdir()
sp.run(["/sbin/mount_apfs","-s",b[0],"-o","ro,nobrowse",vol,dest],check=True)
try:
    assert dest.is_mount() and os.statvfs(dest).f_flag & os.ST_RDONLY and snapshots()[b[0]]==b[1]
    truth=manifest(dest/rel)
    observed=restore("history",row,"end")
    forced=restore("oracle",oracle,"end")
    assert forced==truth and truth.keys()==observed.keys()==initial.keys()
    for i,(off,n) in enumerate(holes):
        assert truth[f"hole{i}/data"]==b"A"*off+bytes(n)+b"A"*(65536-off-n)
    assert all(truth[f"map{i}/data"][5000:5004]==b"NEXT" for i in range(4))
    stale=sorted(k for k in truth if truth[k]!=observed[k])
    assert all(observed[k]==initial[k] for k in stale)
    distinct=sorted(k for k in truth if initial[k]!=truth[k])
    assert len(distinct)==13
    misses={}
    for name in copies[1:]:
        other=controls[name]
        assert other["parent"]==seed["id"]
        received=restore(name,other,"end")
        assert received.keys()==truth.keys()
        misses[name]=sorted(k for k in truth if truth[k]!=received[k])
        print("CONTROL",name,"stale",misses[name],"trees_equal",oracle["tree"]==other["tree"])
    assert not stale or oracle["tree"]!=row["tree"]
    print("RESULT",json.dumps(dict(mode=mode,uuid=b[1],bytes_changed=distinct,stale=stale,
          trees_equal=oracle["tree"]==row["tree"],forced_matches_source=True)))
    if paired:
        assert not stale and not any(misses.values())
        assert all(item["tree"]==oracle["tree"] for item in [row,*controls.values()])
finally:
    sp.run(["/sbin/umount",dest],check=True)
for m in mapped:
    m.close()
held.close()
db.close()
for r in ["history",*copies]:
    cmd(r,"check","--read-data")
print("COMPLETE",arm,mode,"stale_paths",len(stale),"paired verification" if paired else "diagnostic only")
