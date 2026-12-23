"""Synthetic mapping and writer coverage. Run only on disposable hosted Macs."""
from native_matrix import snapshot, invoke, runner
import ctypes as c
import json
import mmap
import os
from pathlib import Path
import secrets
import sqlite3
import subprocess
import tempfile
import time

probe = c.CDLL(str(runner / "mapping.dylib"))
probe.regions.argtypes = [c.c_uint32, c.POINTER(c.c_uint64), c.c_int]
probe.writable_fds.argtypes = probe.regions.argtypes
probe.generation.argtypes = [c.c_char_p]
probe.generation.restype = c.c_uint32
probe.anchor.argtypes = [c.c_char_p]
probe.anchor.restype = c.c_uint64

def sample():
    buf = (c.c_uint64 * 4096)()
    started = time.monotonic()
    n = probe.regions(os.stat(".").st_dev, buf, len(buf))
    if n < 0: raise RuntimeError("incomplete mapping sample %d" % n)
    maps = set(buf[:n])
    k = probe.writable_fds(os.stat(".").st_dev, buf, len(buf))
    if k < 0: raise RuntimeError("incomplete FD sample %d" % k)
    print("SAMPLE regions=%d writable=%d ms=%.3f" % (n, k, 1000*(time.monotonic()-started)), flush=True)
    return maps, set(buf[:k])

def trial(phase):
    os.chdir(tempfile.mkdtemp(dir="/private/tmp",prefix="mapping-"))
    src = Path('src')
    if phase=="current":
        for i in range(500):
            d=Path("cost")/f"{i:03d}"
            d.mkdir(parents=True)
            for j in range(100):
                (d/f"{j:02d}").write_bytes(b"K"*4096)
    probe.use_maximum({"current":0,"maximum":1,"all":2,"selective":3}[phase])
    mapped = ['hot-protected','hot-reader','hot-same','fresh','fresh-sync','fresh-closedfd','fresh-closedfd-sync','hot','hot-sync','hot-fd','hot-fd-sync','hot-unmap','hot-alias','hot-idle','hot-large','hot-transient','hot-gap']
    ordinary = ['append','overwrite','restored','closed','quiet']
    def target(key):
        return src/key/'data'
    handles = {}
    maps = {}
    for key in mapped + ordinary:
        p = target(key)
        p.parent.mkdir(parents=True)
        p.write_bytes(b'A'*(262144 if key=='hot-large' else 4096))
        if key in ('closed','quiet','hot-transient','hot-gap'):
            continue
        f = open(p,'r+b',buffering=0)
        handles[key] = f
        if key in mapped:
            m = mmap.mmap(f.fileno(),0,access=mmap.ACCESS_WRITE,trackfd=False)
            maps[key] = m
            if key.startswith('hot'):
                m[:] = b'H'*len(m)
                m.flush()
            if 'closedfd' in key or key.startswith('hot') and '-fd' not in key:
                handles.pop(key).close()
    target('alias').parent.mkdir()
    os.link(target('hot-alias'),target('alias'))
    sql = src/'sql'
    sql.mkdir()
    db = sqlite3.connect(sql/'db')
    assert db.execute('pragma journal_mode=wal').fetchone()[0]=='wal'
    db.execute('pragma wal_autocheckpoint=0')
    db.execute('create table t(k)')
    db.commit()
    files = {str(p.relative_to(src)): p for p in src.rglob('*') if p.is_file()}
    def live():
        return {k:probe.generation(os.fsencode(p)) for k,p in files.items() if p.exists()}
    marker=probe.anchor(('marker-'+secrets.token_hex(8)).encode())
    assert marker
    # Use the same conservative clock lookup as the restic Data-volume path.
    cs=c.CDLL('/System/Library/Frameworks/CoreServices.framework/CoreServices')
    boundary=cs.FSEventsGetLastEventIdForDeviceBeforeTime
    boundary.argtypes=[c.c_int,c.c_double]
    boundary.restype=c.c_uint64
    # Force separate on-disk event segments for fixture creation and edits.
    # The churn happens in a sibling tree, never in the measured source.
    noise=Path("age")
    noise.mkdir()
    for batch in range(5):
        d=noise/str(batch)
        d.mkdir()
        for j in range(9000):
            (d/f"{j:05d}-synthetic-directory-history-padding").touch()
        time.sleep(2)
        baseline=boundary(os.stat('.').st_dev,int(time.time()))
        if batch>=1 and baseline>marker:
            break
    print("BOUNDARY",phase,marker,baseline,"past setup",baseline>marker,flush=True)
    assert baseline>1
    assert baseline>marker
    with open(target('hot-reader'),'rb') as f:
        reader=mmap.mmap(f.fileno(),0,access=mmap.ACCESS_READ,trackfd=False)
    with open(target('quiet'),'rb') as f:
        quiet_reader=mmap.mmap(f.fileno(),0,access=mmap.ACCESS_READ,trackfd=False)
    old=snapshot()
    for key in ('append','overwrite','restored'):
        f=handles[key]
        s=os.fstat(f.fileno())
        if key=='append':
            f.seek(0,2)
        f.write(b'B'*4096)
        if key=='restored':
            os.utime(f.fileno(),ns=(s.st_atime_ns,s.st_mtime_ns))
        os.fsync(f.fileno())
    target('closed').write_bytes(b'C'*4096)
    for key,m in maps.items():
        if key=='hot-idle':
            continue
        if key=='hot-same':
            m[:]=b'H'*len(m)
        elif key=='hot-large':
            m[131072:135168]=b'X'*4096
        else:
            m[:]=b'M'*len(m)
        if key.endswith('-sync'):
            m.flush()
    maps.pop('hot-unmap').close()
    maps.pop('hot-reader').close()
    assert reader[0]==ord('M')
    address=c.addressof(c.c_char.from_buffer(maps['hot-protected']))
    assert c.CDLL(None).mprotect(c.c_void_p(address),c.c_size_t(4096),mmap.PROT_READ)==0
    db.execute('insert into t values (123)')
    db.commit()
    if phase=='settled':
        time.sleep(10)
    elif phase=='burst':
        for i in range(128):
            maps['hot'][:]=bytes([i])*4096
            db.execute('insert into t values (?)',(i+1000,))
            db.commit()
    def close():
        for m in maps.values():
            m.close()
        for f in handles.values():
            f.close()
        db.close()
    if phase=='closed':
        close()
    before,fd_before=sample()
    # A mapping that exists wholly between samples is a deliberate negative control.
    with open(target('hot-transient'),'r+b',buffering=0) as f:
        with mmap.mmap(f.fileno(),0,access=mmap.ACCESS_WRITE,trackfd=False) as m:
            m[:]=b'Z'*4096
    # A mapping spanning the snapshot but missed by *both* writer samples.
    gap=None
    if phase!='closed':
        with open(target('hot-gap'),'r+b',buffering=0) as f:
            gap=mmap.mmap(f.fileno(),0,access=mmap.ACCESS_WRITE,trackfd=False)
        gap[:]=b'G'*4096
    new=snapshot()
    if gap is not None:
        gap.close()
    after,fd_after=sample()
    probe.map_counters()
    livegen=live()
    subprocess.run([runner/"guard-cost","signal",*(src/key for key in ('hot','hot-idle','hot-reader','hot-same','hot-protected','hot-gap','quiet'))],check=True)
    ids=before|after
    # Resolve all same-device IDs. Only the subsequent diagnostics use the fixture inventory.
    fd_ids=sorted(fd_before|fd_after)
    map_ids=sorted(ids)
    sampled=sorted(k for k,p in files.items() if p.exists() and p.stat().st_ino in ids)
    print("SAMPLED",phase,json.dumps(sampled),flush=True)
    try:
        invoke("TestMapCoverage",phase,OLD_NAME=old['SnapshotName'],OLD_UUID=old['SnapshotUUID'],NEW_NAME=new['SnapshotName'],NEW_UUID=new['SnapshotUUID'],MARKER=str(marker),BASELINE=str(baseline),FD_IDS=json.dumps(fd_ids),MAP_IDS=json.dumps(map_ids),MAPPED=json.dumps(sampled),LIVEGEN=json.dumps(livegen))
    finally:
        if phase!='closed':
            close()
        reader.close()
        quiet_reader.close()

for phase in ('all','selective'):
    trial(phase)
