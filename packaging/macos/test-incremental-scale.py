"""Run only on a hosted macOS runner. Every state path belongs to this fixture."""
import ctypes
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile
import time

if sys.platform != "darwin" or os.geteuid() or os.getenv("RESTIC_EPHEMERAL_MAC") != "1":
    raise SystemExit("requires the isolated privileged macOS CI job")
binary = str(Path(sys.argv[1]).resolve())
out = Path(sys.argv[2]).resolve()
count = int(sys.argv[3])
assert count in (100000, 500000, 10000000)
stage = sys.argv[4]
paced = os.getenv("SCALE_PACED") == "1"
state = out.parent / "fixture.json"
if stage == "generate":
    root = Path(tempfile.mkdtemp(dir="/private/tmp", prefix="apfs-perf-"))
else:
    root = Path(json.loads(state.read_text())["root"])
    assert root.parent == Path("/private/tmp") and root.name.startswith("apfs-perf-")
    assert not root.is_symlink() and root.stat().st_uid == 0
os.chdir(root)
os.umask(0o022)
src = root / "src"
if stage == "generate": src.mkdir()
env = {k:v for k,v in os.environ.items() if not k.startswith("RESTIC_")}
env.update(RESTIC_REPOSITORY=str(root / "repo"), RESTIC_CACHE_DIR=str(root / "cache"),
           RESTIC_PASSWORD="disposable-runner-fixture", GOMEMLIMIT="3GiB")
libc = ctypes.CDLL(None, use_errno=True)
def clone(a,b):
    if libc.clonefile(os.fsencode(a), os.fsencode(b), 0):
        raise OSError(ctypes.get_errno(), "clonefile failed")

attr = b"com.example.restic.fixture"
def get_attr(p):
    buf=ctypes.create_string_buffer(32)
    if libc.getxattr(os.fsencode(p),attr,buf,32,0,0)!=32:
        raise OSError(ctypes.get_errno(), "getxattr failed",str(p))
    return buf.raw

def run(*args):
    return subprocess.check_output([binary, *args], env=env, text=True)

def free():
    return shutil.disk_usage(root).free / (1<<30)

def check_space():
    if free() < 5:
        raise RuntimeError("runner has under 5 GiB left")

def folder(d):
    return f"src/g{d//100:04d}/d{d%100:02d}"

def original(k):
    return hashlib.sha256(f"old-{k}".encode()).digest()

def new(k):
    return hashlib.sha256(f"new-{k}".encode()).digest()

def report(task, n, start):
    print(f"FIXTURE task={task} files={n} seconds={time.monotonic()-start:.2f} free_GiB={free():.2f}",flush=True)
    check_space()

# Source data is deterministic. On small disks share initial APFS data
# blocks across directories while preserving distinct inodes and paths.
shared = (free() < count*4608/(1<<30)+12) if stage == "generate" else json.loads(state.read_text())["shared"]
print(f"CONFIG files={count} changed={count//10} clone_groups={shared} free_GiB={free():.2f}",flush=True)
if stage=="generate":
    state.write_text(json.dumps(dict(root=str(root),shared=shared)))
    start = time.monotonic()
    for d in range(count//100):
        path=folder(d)
        os.makedirs(path)
        for j in range(100):
            p=f"{path}/f{j:02d}"
            k=d*100+j
            if shared and d%100:
                clone(f"{folder(d-d%100)}/f{j:02d}", p)
            else:
                with open(p,"xb") as f:
                    f.write(original(k))
        if (d+1)%1000==0:
            report("generate",(d+1)*100,start)
    sys.exit(0)

# 5% clustered and 5% distributed. Across every 100 folders, edit
# 5 entire directories plus ten entries each in the next 50 directories.
def edits(d):
    return 100 if d%100<5 else (10 if d%100<55 else 0)

def mutate():
    start=time.monotonic()
    changed=0
    for d in range(count//100):
        path=folder(d)
        for j in range(edits(d)):
            p=f"{path}/f{j:02d}"
            k=d*100+j
            op=j%10
            if op==0:
                st=os.stat(p)
                with open(p,"r+b") as f:
                    f.seek(15)
                    x=f.read(1)[0]
                    f.seek(15)
                    f.write(bytes([x^255]))
                os.utime(p,ns=(st.st_atime_ns,st.st_mtime_ns))
            elif op==1:
                with open(p,"ab") as f: f.write(new(k))
            elif op==2: os.truncate(p,7)
            elif op==3: os.rename(p,p+"-renamed")
            elif op==4:
                os.unlink(p)
                with open(p+"-added","xb") as f: f.write(new(k))
            elif op==5:
                with open(p+".tmp","xb") as f: f.write(new(k))
                os.replace(p+".tmp",p)
            elif op==6: os.chmod(p,0o640)
            elif op==7:
                os.truncate(p,0)
                os.truncate(p,32)
            elif op==8:
                os.unlink(p)
                clone(f"{path}/f{j-7:02d}",p)
            else:
                if libc.setxattr(os.fsencode(p),attr,new(k),32,0,0):
                    raise OSError(ctypes.get_errno(), "setxattr failed")
            changed+=1
            if paced and changed%250==0:
                # Limit source-side bursts, outside the timed backup.
                time.sleep(.15)
        if (d+1)%1000==0: report("mutate",changed,start)
    assert changed==count//10

if stage=="native-mutate" and os.getenv("GITHUB_ACTIONS")=="true" and os.getenv("NATIVE_RUN")=="1":
    mutate()
    sys.exit(0)

def snapshots():
    return json.loads(run("snapshots","--json"))

results={} if stage in ("live-daemon","paired") else json.loads((out/"results.json").read_text())
def backup(mode, *options, label=None):
    label = label or mode
    check_space()
    cmd=[binary,"backup","--use-fs-snapshot","--no-scan","--resume=false",
         "--fsevents-autostart=false","--fsevents-socket",str(root/"sock"),
         "--exclude-tm-excluded=false","--index-cache-size","512",*options,"src"]
    log=out/(label+".log")
    print(f"START mode={label} free_GiB={free():.2f}",flush=True)
    with log.open("w") as f:
        proc=subprocess.Popen(["/usr/bin/time","-l",*cmd],env=env,stdout=f,stderr=subprocess.STDOUT)
        started=time.monotonic()
        while proc.poll() is None:
            try:
                proc.wait(timeout=60)
            except subprocess.TimeoutExpired:
                report(mode, count, started)
                for pid in subprocess.run(["/usr/bin/pgrep","-P",str(proc.pid)],capture_output=True,text=True).stdout.splitlines() if proc.poll() is None else []:
                    subprocess.run(["/bin/ps","-p",pid,"-o","pid,rss,time,%cpu,comm"])
    text=log.read_text()
    print(text[-3500:],flush=True)
    if proc.returncode: raise subprocess.CalledProcessError(proc.returncode,cmd)
    wall,user,system=map(float,re.search(r"([.\d]+) real\s+([.\d]+) user\s+([.\d]+) sys",text).groups())
    rss=int(re.search(r"(\d+)\s+maximum resident set size",text)[1])
    snaps=snapshots()
    assert len(snaps)==(1 if mode=="initial" else 2),len(snaps)
    snap=max(snaps,key=lambda s:s["time"])
    if mode!="initial": assert snap["parent"]==results["initial"]["id"]
    summary=snap["summary"]
    assert summary["total_files_processed"]==count,summary
    plan=re.findall(r"(?:fsevents|apfs) \[([^]]+)\]",text)
    row=dict(mode=label,selected=plan[-1] if plan else "scan",wall=wall,cpu=round(user+system,2),
             cpu_percent=round(100*(user+system)/wall,1),rss_mib=round(rss/2**20,1),
             files=summary["total_files_processed"],added=summary["data_added_packed"],
             id=snap["id"],tree=snap["tree"])
    results[label]=row
    print("MEASURE",json.dumps(row),flush=True)
    (out/"results.json").write_text(json.dumps(results,indent=2))
    return row

def verify_sample(mode):
    # Include both hot and untouched directories. Restore outside measured time.
    target=root/"restored"
    run("restore","latest","--target",str(target),"--verify","--include","/src/g0000/d00","--include","/src/g0000/d99")
    for d in (0,99):
        p=Path(folder(d))
        dst=target/p
        assert set(os.listdir(p))==set(os.listdir(dst))
        for name in os.listdir(p):
            x,y=p/name,dst/name
            assert x.read_bytes()==y.read_bytes() and (x.stat().st_mode&0o777)==(y.stat().st_mode&0o777),(mode,x)
            if d==0 and name.endswith("9"):
                assert get_attr(x)==get_attr(y)
    shutil.rmtree(target)

def run_mode(mode,flags, label=None):
    for name in ("repo","cache"):
        subprocess.run(["/bin/cp","-cR",name+"-base",name],check=True)
    time.sleep(3)
    return backup(mode,*flags,label=label)

def daemon_status(label):
    state=json.loads(run("fseventsd","status","--json","--socket",str(root/"sock")))
    d=state.get("daemon") or {}
    info={k:d.get(k) for k in ("full_scan_required","coverage_failure","history_done","dirty_count","min_event_id","current_event_id")}
    print("COVERAGE",label,json.dumps(info),flush=True)

def journal_stats():
    counts={k:0 for k in ("user_drop","kernel_drop","wrapped","root_changed","mount","unmount","zero_id","events")}
    with open("events.wal","rb") as f:
        for line in f:
            rec=json.loads(line)
            if rec.get("kind")!="event":continue
            counts["events"]+=1
            counts["zero_id"]+=int(not rec.get("id"))
            flags=rec.get("flags",0)
            for bit,label in [(2,"user_drop"),(4,"kernel_drop"),(8,"wrapped"),(32,"root_changed"),(64,"mount"),(128,"unmount")]:
                if flags&bit:counts[label]+=1
    print("EVENT_FLAGS",json.dumps(counts),flush=True)
    (out/"event-flags.json").write_text(json.dumps(counts))

oracle = binary + "-oracle"
def verify_all(row):
    runenv=dict(env, RESTIC_EPHEMERAL_MAC="1", SCALE_FILES=str(count), SCALE_SHARED=str(int(shared)),
                SCALE_SNAPSHOT=row["id"], RESTIC_TEST_PASSWORD=env["RESTIC_PASSWORD"])
    subprocess.run([oracle,"-test.v","-test.run","^TestPublishedIncrementalScale$","-test.timeout","30m"],env=runenv,check=True)
    run("check","--read-data")


if stage == "paired":
    # Only in the hosted job. Compare the same source at identical absolute
    # paths. Both binaries start from the same empty repo, then the exact
    # same parent written by the prior binary, including its cursor and cache.
    current = binary
    prior = binary + "-prior"
    run("init")
    Path("cache").mkdir(exist_ok=True)
    for name in ("repo", "cache"):
        os.rename(name, name + "-base")
    baseline = None
    for variant, binary in [("initial", prior), ("current-1", current),
                            ("no-hints", current), ("current-2", current), ("prior-2", prior)]:
        flags = ["--use-fsevents"]
        if variant == "no-hints":
            flags.append("--apfs-clone-dedupe=false")
        row = run_mode("initial", flags, variant)
        if baseline is None:
            baseline = row
            assert list(Path("cache").glob("restic-fsevents-cursor-*"))
            for name in ("repo", "cache"):
                os.rename(name, name + "-parent")
        else:
            assert row["tree"] == baseline["tree"], (variant, row, baseline)
            for name in ("repo", "cache"):
                shutil.rmtree(name)
    for name in ("repo", "cache"):
        shutil.rmtree(name + "-base")
        os.rename(name + "-parent", name + "-base")
    mutate()
    expected = None
    for label, binary in [("disk-current-1", current), ("disk-prior-1", prior),
                          ("disk-prior-2", prior), ("disk-current-2", current), ("scan", current)]:
        mode = "scan" if label == "scan" else "disk-history"
        row = run_mode(mode, [] if mode == "scan" else ["--use-fsevents"], label)
        assert row["selected"] == mode, row
        if expected is None:
            expected = row["tree"]
        assert row["tree"] == expected, (label, row["tree"], expected)
        verify_sample(label)
        verify_all(row)
        for name in ("repo", "cache"):
            shutil.rmtree(name)
    print("MATCHED paired initial and incremental trees, all edited files, sample restores and encrypted packs")
    sys.exit(0)

if stage=="live-daemon":
    run("init")
    daemon_log=(out/"daemon.log").open("w")
    daemon=subprocess.Popen([binary,"fseventsd","--socket",str(root/"sock"),"--journal",str(root/"events.wal"),
                             "--watch",str(src),"--latency","100ms"],env=env,stdout=daemon_log,stderr=subprocess.STDOUT)
    def stop():
        if daemon.poll() is None:
            daemon.terminate()
            _,status,usage=os.wait4(daemon.pid,0)
            daemon.returncode=os.waitstatus_to_exitcode(status)
            stats=dict(cpu=round(usage.ru_utime+usage.ru_stime,2),rss_mib=round(usage.ru_maxrss/2**20,2),journal_bytes=os.stat("events.wal").st_size)
            print("DAEMON",json.dumps(stats),flush=True)
            (out/"daemon.json").write_text(json.dumps(stats))
        daemon_log.close()
    try:
        for i in range(100):
            if "history_done=true" in run("fseventsd","status","--socket",str(root/"sock")):break
            time.sleep(.15)
        else: raise RuntimeError("daemon did not initialize")
        backup("initial","--use-fsevents","--apfs-snapshot-diff")
        assert list(Path("cache").glob("restic-fsevents-cursor-*"))
        assert list(Path("cache").glob("restic-apfs-diff-*"))
        # Keep the cache exclusion path and repository ID identical across modes.
        for name in ("repo","cache"): os.rename(name,name+"-base")
        daemon_status("before-mutations")
        mutate()
        time.sleep(2)
        daemon_status("after-mutations")
        run_mode(stage,["--use-fsevents"])
        daemon_status("after-backup")
    finally:
        stop()
        journal_stats()
elif stage=="disk-history":
    run_mode(stage,["--use-fsevents"])
elif stage=="snapshot-diff":
    run_mode(stage,["--apfs-snapshot-diff"])
elif stage=="scan":
    run_mode(stage,[])
else:
    raise ValueError(stage)
verify_sample(stage)
if paced or stage=="scan" or results[stage]["tree"]!=results["live-daemon"]["tree"]:
    # All modes must yield one identical root. Verify every path,
    # every blob ID and every expected fixture xattr in that tree.
    verify_all(results[stage])
for name in ("repo","cache"):
    shutil.rmtree(name)
if paced:
    assert results[stage]["selected"]=="live-daemon","paced run had no daemon coverage"
    print("MATCHED live daemon, restored samples, checked expected tree and packs",flush=True)
elif stage=="scan":
    assert len(results)==5
    assert len({results[m]["tree"] for m in results if m!="initial"})==1,"incremental trees differ"
    assert all(results[m]["selected"]==m for m in results if m!="initial"),"unavailable plan, see results"
    print("MATCHED all four published trees, restored samples and checked final encrypted packs",flush=True)
