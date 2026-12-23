"""Synthetic child writers on a disposable GitHub Mac. No login or service data."""
from pathlib import Path
import ctypes as c
import hashlib
import json
import mmap
import os
import secrets
import statistics
import subprocess
import sys
import tempfile
import time

workers = 32
script = Path(__file__).resolve()
if sys.argv[1] != "child":
    from native_matrix import guard, invoke, runner, snapshot

    probe = c.CDLL(str(runner / "mapping.dylib"))
    probe.fixture_start.argtypes = [c.c_int]
    probe.fixture_start.restype = c.c_uint64
    probe.child_objects.argtypes = [c.c_int, c.c_uint64, c.c_int, c.c_uint32, c.POINTER(c.c_uint64), c.c_int]
    probe.anchor.argtypes = [c.c_char_p]
    probe.anchor.restype = c.c_uint64

def child(number):
    root = Path("src") / f"writer-{number:02d}"
    for name in ["open", "mapped", "alias", "closed", "gap", "quiet", "protected", "reader"]:
        d = root / name
        d.mkdir(parents=True)
        if name == "alias":
            os.link(root/"mapped"/"data", d/"data")
        else:
            (d/"data").write_bytes(b"A"*4096)
    def mapping(name):
        with open(root/name/"data", "r+b", buffering=0) as f:
            return mmap.mmap(f.fileno(), 0, access=mmap.ACCESS_WRITE, trackfd=False)
    with open(root/"reader"/"data","rb") as f:
        reader=mmap.mmap(f.fileno(),0,access=mmap.ACCESS_READ,trackfd=False)
    with open(root/"quiet"/"data","rb") as f:
        quiet=mmap.mmap(f.fileno(),0,access=mmap.ACCESS_READ,trackfd=False)
    protected=mapping("protected")
    detached=mapping("reader")
    for region in (protected,detached):
        region[:]=b"H"*4096
        region.flush()
    m = mapping("mapped")
    m[:] = b"H"*4096
    m.flush()
    with open(root/"open"/"data", "r+b", buffering=0) as writer:
        print("ready", flush=True)
        assert input()=="change"
        writer.write(b"B"*4096)
        os.fsync(writer.fileno())
        protected[:]=b"P"*4096
        address=c.addressof(c.c_char.from_buffer(protected))
        assert c.CDLL(None).mprotect(c.c_void_p(address),c.c_size_t(4096),mmap.PROT_READ)==0
        detached[:]=b"R"*4096
        detached.close()
        assert reader[0]==ord("R")
        m[:] = b"M"*4096
        (root/"closed"/"data").write_bytes(b"C"*4096)
        print("changed", flush=True)
        assert input()=="gap"
        short = mapping("gap")
        short[:] = b"G"*4096
        print("gap", flush=True)
        assert input()=="release-gap"
        short.close()
        print("released", flush=True)
        assert input()=="done"
    m.close()
    protected.close()
    reader.close()
    quiet.close()

def test(background):
    os.chdir(tempfile.mkdtemp(dir="/private/tmp",prefix="multi-writer-"))
    dev = os.stat(".").st_dev
    probe.region_query(2)
    probe.use_maximum(3)
    children = []
    def exchange(command,expected):
        for p,_ in children:
            if command:
                print(command,file=p.stdin,flush=True)
        for p,_ in children:
            assert p.stdout.readline().strip()==expected, (p.pid,expected)
    def sample(count):
        start = time.monotonic()
        by_kind = [set(),set(),set()]
        ids=(c.c_uint64*8192)()
        for p,stamp in children[:count]:
            for k in [0,1]:
                n=probe.child_objects(p.pid,stamp,k,dev,ids,len(ids))
                if n<0:
                    raise RuntimeError(("incomplete sample",p.pid,k,n))
                by_kind[k].update(ids[:n])
                if p != children[0][0]:
                    by_kind[2].update(ids[:n])
        return by_kind,(time.monotonic()-start)*1000
    try:
        for i in range(workers):
            p=subprocess.Popen([sys.executable,"-IB",script,"child",str(i)],stdin=subprocess.PIPE,stdout=subprocess.PIPE,stderr=subprocess.PIPE,text=True)
            stamp=probe.fixture_start(p.pid)
            assert stamp>0
            children.append((p,stamp))
        exchange(None,"ready")
        for i in range(background//100):
            d=f"src/cold/g{i//100:03d}/d{i%100:02d}"
            os.makedirs(d)
            for j in range(100):
                with open(f"{d}/f{j:02d}","xb") as f:
                    f.write(hashlib.sha256(f"{i}:{j}".encode()).digest())
            if (i+1)%2000==0:
                print("BACKGROUND",(i+1)*100,flush=True)
                guard()
        # Children have inherited only pipes. No source-path inventory is
        # provided to the planner, including for alias resolution.
        p,stamp=children[0]
        tiny=(c.c_uint64*1)()
        assert probe.child_objects(p.pid,stamp+1,1,dev,tiny,1)<0
        assert probe.child_objects(p.pid,stamp,1,dev,tiny,0)<0
        for count in (1,8,32):
            samples=[sample(count)[1] for _ in range(5)]
            print("PROCESS count=%d median_ms=%.3f min_ms=%.3f max_ms=%.3f"%(count,statistics.median(samples),min(samples),max(samples)),flush=True)
        probe.map_counters()
        probe.report_tails()
        checks=Path("identity")
        checks.mkdir()
        for key in ["unchanged","deleted","renamed","replaced","overwritten"]:
            (checks/key).write_bytes(b"A"*4096)
        marker=probe.anchor(("barrier-"+secrets.token_hex(8)).encode())
        assert marker
        cs=c.CDLL('/System/Library/Frameworks/CoreServices.framework/CoreServices')
        boundary=cs.FSEventsGetLastEventIdForDeviceBeforeTime
        boundary.argtypes=[c.c_int,c.c_double]
        boundary.restype=c.c_uint64
        for batch in range(6):
            d=Path("age")/str(batch)
            d.mkdir(parents=True)
            for j in range(9000):
                (d/f"{j:05d}-synthetic-unrelated-events").touch()
            time.sleep(2)
            baseline=boundary(dev,int(time.time()))
            if batch>=1 and baseline>marker:
                break
        print("BOUNDARY",marker,baseline,"past_setup",baseline>marker,flush=True)
        assert baseline>marker
        old=snapshot()
        exchange("change","changed")
        before,pre=sample(workers)
        exchange("gap","gap")
        new=snapshot()
        exchange("release-gap","released")
        after,post=sample(workers)
        probe.map_counters()
        probe.report_tails()
        # Outside the archive root. Exercise live drift against the pinned B view.
        (checks/"deleted").unlink()
        (checks/"renamed").rename(checks/"moved")
        (checks/"temp").write_bytes(b"C"*4096)
        (checks/"temp").replace(checks/"replaced")
        (checks/"overwritten").write_bytes(b"B"*4096)
        fds=before[0]|after[0]
        maps=before[1]|after[1]
        print("SAMPLING pre_ms=%.3f post_ms=%.3f fds=%d maps=%d"%(pre,post,len(fds),len(maps)),flush=True)
        # Baseline and writer information only. The expected file list is used
        # separately in the test to check contents after the plans are built.
        invoke("TestMultiWriterScale",str(background),OLD_NAME=old["SnapshotName"],OLD_UUID=old["SnapshotUUID"],NEW_NAME=new["SnapshotName"],NEW_UUID=new["SnapshotUUID"],MARKER=str(marker),BASELINE=str(baseline),FD_IDS=json.dumps(sorted(fds)),MAP_IDS=json.dumps(sorted(maps)),WORKERS=str(workers),PARTIAL_IDS=json.dumps(sorted(before[2]|after[2])))
        for p,_ in children:
            print("done",file=p.stdin,flush=True)
        for p,stamp in children:
            assert p.wait(timeout=20)==0
            assert probe.child_objects(p.pid,stamp,1,dev,tiny,1)<0
        print("CONTROLS stale_identity=reject truncated=reject exited=reject",flush=True)
    finally:
        for p,_ in children:
            p.stdin.close()
        for p,_ in children:
            if p.poll() is None:
                p.wait(timeout=15)
            if p.returncode:
                print(p.stderr.read()[-600:],flush=True)

if sys.argv[1]=="child":
    child(int(sys.argv[2]))
else:
    count=int(sys.argv[1])
    assert count in (10000,100000,2000000)
    test(count)
