"""Fresh hosted machine, one signed seed and one signed selective invocation."""
import ctypes
import json
import os
from pathlib import Path
import plistlib
import re
import shutil
import subprocess
import sys
import time
import traceback

assert __debug__ and os.geteuid()==0 and os.getenv("RESTIC_EPHEMERAL_MAC")=="1"
assert os.getenv("GITHUB_ACTIONS")=="true" and sys.platform=="darwin"
top=Path.cwd()
runner=Path(os.environ["RUNNER_TEMP"]).resolve()
report=runner/"report"
profiles=top/"fixtures/packaging/macos/profiles"
variant=sys.argv[1]
assert variant in ("pilot","short","long")
pilot=variant=="pilot"
volume=Path("/System/Volumes/Data")
state=Path("/Volumes/ResticV3Bench")
info=plistlib.loads(subprocess.check_output(["diskutil","info","-plist",state]))
assert info["VolumeUUID"]==os.environ["STATE_UUID"] and info["MountPoint"]==str(state)
assert state.is_mount() and state.stat().st_dev!=volume.stat().st_dev
state=state/"job"
state.mkdir(mode=0o700)
signed=top/"package/restic-macos"
control=runner/"control"
lib=ctypes.CDLL(str(runner/"meter.dylib"))
sys.path.insert(0,str(profiles))
sys.argv=[str(profiles/"run.py"),"short" if pilot else variant]
program=(profiles/"run.py").read_text()
assert program.count("    forest = seed(job.guard)")==1
env={"__file__":sys.argv[0]}
exec(program.split("    forest = seed(job.guard)")[0],env)
from volume import clone
job=env["job"]
root=Path.cwd()
assert root.parent==Path("/private/tmp") and root.name.startswith("measured-")
src=root/"src"
working=state/"current"
working.mkdir()
base=state/"baseline"
settings=dict(job.env,RESTIC_CACHE_DIR=str(working/"cache"),RESTIC_REPOSITORY=str(working/"repo"),
              GOMAXPROCS="4",GOMEMLIMIT="3GiB",TMPDIR=str(state))
args=["backup","--use-fs-snapshot","--apfs-snapshot-volume",str(volume),"--one-file-system",
      "--resume=false","--no-scan","--apfs-sparse=true","--apfs-clone-dedupe=false",
      "--exclude-tm-excluded=false","--exclude-cloud-files=false","--use-fsevents=false",
      "--apfs-snapshot-diff=false","--storage-profile","none","--compression","auto"]
flags={"seed":["--apfs-indexed-replication"],"indexed":["--apfs-indexed-replication"],
       "native":["--apfs-native-diff"],"walk":[],"forced":["--force"]}
def emit(event,**fields):
    row=dict(event=event,profile=variant,elapsed=round(time.monotonic()-job.started,3),
             free=shutil.disk_usage(state).free,**fields)
    print("BENCH",json.dumps(row),flush=True)
    with (report/"results.jsonl").open("a") as f:
        print(json.dumps(row),file=f)

def disk():
    output=subprocess.check_output(["/usr/sbin/ioreg","-r","-c","IOBlockStorageDriver","-d","1","-l"])
    fields=[re.findall(rb'"Bytes \('+key+rb'\)"\s*=\s*(\d+)',output) for key in (b"Read",b"Write")]
    assert fields[0] and len(fields[0])==len(fields[1])
    return [sum(map(int,f)) for f in fields]

def size(path):
    return int(subprocess.check_output(["du","-sk",path]).split()[0])*1024 if path.exists() else 0

def cli(*argv,extra=None,binary=signed):
    return subprocess.check_output([binary,*argv],env=dict(settings,**(extra or {})),text=True)

def timed(mode,command,extra):
    job.stage=mode
    log=report/(mode+".log")
    before=[size(working/d) for d in ("repo","cache")]
    emit("START",mode=mode,repo_cache=before)
    start_free=minimum=job.guard()
    d0=disk()
    start=last=time.monotonic()
    io=(ctypes.c_uint64*2)()
    read=written=0
    with log.open("w") as f:
        proc=subprocess.Popen(command,env=dict(settings,**extra),stdout=f,stderr=subprocess.STDOUT)
        try:
            while True:
                if lib.sample(proc.pid,io)==0:
                    read=max(read,io[0])
                    written=max(written,io[1])
                pid,status,usage=os.wait4(proc.pid,os.WNOHANG)
                if pid:
                    proc.returncode=os.waitstatus_to_exitcode(status)
                    break
                now=time.monotonic()
                minimum=min(minimum,job.guard())
                if now-last>=90:
                    emit("RUNNING",mode=mode,seconds=round(now-start),io=[read,written])
                    last=now
                time.sleep(.1)
        finally:
            if proc.returncode is None:
                proc.terminate()
                proc.wait(timeout=60)
    seconds=time.monotonic()-start
    d1=disk()
    raw=log.read_text()
    print(raw[-2800:],flush=True)
    after=[size(working/d) for d in ("repo","cache")]
    emit("MEASURE",mode=mode,rc=proc.returncode,seconds=round(seconds,3),
         user=usage.ru_utime,system=usage.ru_stime,peak_rss=usage.ru_maxrss,
         sampled_io=[read,written],driver_io=[b-a for a,b in zip(d0,d1)],
         peak_free_drop=start_free-minimum,repo_cache=after)
    assert proc.returncode==0,mode
    return raw

def records():
    return json.loads(cli("snapshots","--json"))

def published(mode,expected,seed=None,pair=None):
    indexed=mode in ("seed","indexed")
    command=[signed if indexed else control,*args,*flags[mode],src]
    extra={} if indexed else dict(PAIR_NAME=pair[0],PAIR_UUID=pair[1])
    raw=timed(mode,command,extra)
    assert "indexed fallback:" not in raw,mode
    if indexed:
        assert "indexed mode="+("seed" if mode=="seed" else "selective")+" " in raw
        ident,tree,name,uid,image=re.search(r"indexed committed parent=(\w+) tree=(\w+) source=(\S+) uuid=(\S+) image_bytes=(\d+)",raw).groups()
        pair=(name,uid)
        if seed:
            assert re.search(r"reused_dirs=[1-9]",raw) and "indexed delta " in raw
    else:
        assert "PINNED_CONTROL "+pair[0]+" "+pair[1] in raw
        if mode=="native":
            assert "apfs [native]: full directory walk" in raw and "full read required" not in raw
    snaps=records()
    assert len(snaps)==(2 if seed else 1)
    row,=[s for s in snaps if not seed or s["id"]!=seed["id"]]
    if indexed:
        assert (row["id"],row["tree"])==(ident,tree)
    assert row["paths"]==[str(src)]
    assert row.get("parent")== (seed["id"] if seed and mode!="forced" else None)
    stats=row["summary"]
    emit("PUBLISHED",mode=mode,snapshot=row["id"],tree=row["tree"],source=pair[1],
         parent=row.get("parent"),summary=stats)
    assert stats["total_files_processed"]==expected,(expected,stats)
    return row,pair

pins={}
def pin(pair):
    name,uid=pair
    assert re.fullmatch(r"[0-9A-Fa-f-]{36}",uid) and name.startswith("com.apple.TimeMachine.")
    current=plistlib.loads(subprocess.check_output(["diskutil","apfs","listSnapshots","-plist",volume]))
    assert [x["SnapshotUUID"] for x in current["Snapshots"] if x["SnapshotName"]==name]==[uid]
    stamp=name.removeprefix("com.apple.TimeMachine.").removesuffix(".local")
    assert re.fullmatch(r"[0-9-]+",stamp)
    parent=Path("/private/var/run/restic-apfs")
    assert parent.resolve()==parent and parent.stat().st_uid==0 and parent.stat().st_mode & 0o077==0
    m=parent/("snap-"+stamp+"-"+uid.upper())
    m.mkdir(mode=0o700,exist_ok=True)
    assert not m.is_symlink() and not m.is_mount() and not any(m.iterdir())
    subprocess.run(["/sbin/mount_apfs","-s",name,"-o","ro,nobrowse",volume,m],check=True)
    assert m.is_mount() and os.statvfs(m).f_flag & os.ST_RDONLY
    pins[uid]=(os.open(m,os.O_RDONLY),m)
    return m/src.relative_to("/")

def verify(mode,row,frozen,names):
    out=state/("restore-"+mode)
    assert not out.exists()
    options=[]
    for name in names:
        options.extend(["--include",str(src/name)])
    start=time.monotonic()
    cli("restore",row["id"],"--target",out,"--verify",*options)
    subprocess.run([sys.executable,top/"packaging/macos/replication/bounded-profiles/verify.py",
                    frozen,out/src.relative_to("/"),mode,*names],check=True)
    assert out.parent==state and not out.is_symlink() and not out.is_mount()
    shutil.rmtree(out)
    restored=time.monotonic()
    cli("check")
    emit("CHECKED",mode=mode,samples=len(names),tree=row["tree"],
         restore_verify_cleanup_s=round(restored-start,3),check_s=round(time.monotonic()-restored,3))

def witnesses(frozen):
    if pilot:
        return ["q0/f0000","q0/f0001","q1/pair","q1/another","q9/new","q9/f0000","q98/f0099"]
    names=[]
    wide=env["wide"][0]
    for i in range(0,256,2):
        pair=[f"{wide}/keep-{j:06d}"[4:] for j in (i,i+1)]
        if (frozen/pair[0]).stat().st_size<=2<<20 and (frozen/pair[0]).samefile(frozen/pair[1]):names+=pair
        if len(names)==8:break
    assert len(names)>=4
    per={}
    for path,shape in env["tree"]:
        if shape.slot==0:continue
        for op,i,name in env["names"](path,shape):
            if op=="removed" or per.get(op,0)>=2:continue
            if (frozen/name[4:]).stat().st_size<=2<<20:
                names.append(name[4:])
                per[op]=per.get(op,0)+1
        if len(per)>=5 and min(per.values())>=2:break
    assert len(per)>=4
    print("SAMPLE_CATEGORIES",per,flush=True)
    return names

def run():
    emit("GENERATE")
    if pilot:
        src.mkdir()
        for i in range(100):
            folder=src/f"q{i}"
            folder.mkdir()
            for j in range(100):
                (folder/f"f{j:04d}").write_bytes(bytes((i,j)))
        os.link(src/"q0/f0000",src/"q1/pair")
        os.link(src/"q0/f0001",src/"q1/another")
        os.symlink("../q0/f0000",src/"q1/symlink")
        initial,total=10002,10003
    else:
        initial,total=env["prior_count"],env["total"]
        forest=env["seed"](job.guard)
        env["payload"].adapt=None
        print("FOREST",forest,flush=True)
    assert total=={"pilot":10003,"short":9065282,"long":9268755}[variant]
    emit("GENERATED",initial=initial,total=total)
    cli("init")
    seed,a=published("seed",initial)
    pin(a)
    extra=dict(PAIR_NAME=a[0],PAIR_UUID=a[1],PAIR_RECORD="yes",PAIR_BASE=seed["id"],PAIR_TREE=seed["tree"])
    recorded=cli(*args,*flags["native"],"--parent",seed["id"],src,binary=control,extra=extra)
    assert "BASELINE_BOUND "+seed["id"]+" "+a[1] in recorded,recorded
    assert records()==[seed]
    working.rename(base)
    emit("BASELINE",uuid=a[1],tree=seed["tree"],snapshot=seed["id"])
    if pilot:
        (src/"q0/f0000").write_bytes(b"rewrite")
        (src/"q9/new").write_bytes(b"new")
        (src/"q9/f0000").write_bytes(b"other")
        time.sleep(2)
    else:
        env["mutate"](check=job.guard)
        print("VALIDATED_GENERATOR",env["validate"](),flush=True)
    emit("MUTATED")
    results={}
    failures=[]
    b=None
    for mode in ["indexed","native","walk","forced"]:
        start=time.monotonic()
        assert not working.exists()
        shutil.copytree(base,working,copy_function=clone)
        emit("CLONED",mode=mode,seconds=time.monotonic()-start)
        try:
            row,pair=published(mode,total,seed,b)
            if mode=="indexed":
                b=pair
                assert a[1]!=b[1]
                frozen=pin(b)
                names=witnesses(frozen)
            assert pair==b
            results[mode]=(row["tree"],row["summary"]["total_bytes_processed"])
            verify(mode,row,frozen,names)
        except Exception:
            traceback.print_exc()
            failures.append(mode)
            if b is None or mode=="indexed":
                raise
        finally:
            assert working.parent==state and working.is_dir() and not working.is_symlink() and not working.is_mount()
            shutil.rmtree(working)
    assert not failures and len(results)==4 and len(set(results.values()))==1,(failures,results)
    assert seed["tree"]!=results["forced"][0]
    emit("COMPLETE",a=a[1],b=b[1],files=total,results=results)

try:
    run()
finally:
    for fd,m in pins.values():
        os.close(fd)
        subprocess.run(["/sbin/umount",m],check=True)
