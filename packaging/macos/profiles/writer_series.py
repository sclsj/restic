"""Compare the legacy silent-writer fixtures with real native APFS change IDs."""
from native_matrix import snapshot, pair, probe
import ctypes as c
import hashlib
import json
import mmap
import os
from pathlib import Path
import re
import shutil
import sqlite3
import stat
import subprocess as sp
import sys
import tempfile
import time
import traceback

assert __debug__ and sys.platform == 'darwin' and os.geteuid() == 0
assert os.getenv('RESTIC_EPHEMERAL_MAC') == '1'

def trial(kind):
    root = Path(tempfile.mkdtemp(dir='/private/tmp'))
    os.chdir(root)
    src = Path('src')
    src.mkdir()
    cases = 'append overwrite restored mapped detached hard sibling recheck closed metadata hot'.split()
    for name in cases + ['alias', 'sql']:
        (src/name).mkdir()
        if name in cases:
            (src/name/'data').write_bytes(b'A'*4096)
    os.link(src/'hard/data', src/'alias/link')
    (src/'sibling/beacon').write_bytes(b'0')
    handles = {k: open(src/k/'data', 'r+b', buffering=0) for k in cases if k not in ('closed','metadata')}
    maps = {k: mmap.mmap(handles[k].fileno(), 0, access=mmap.ACCESS_WRITE, trackfd=False)
            for k in ('mapped','detached','hot')}
    handles.pop('detached').close()
    # A mapping already dirtied before the baseline can behave differently
    # from the first store to a clean mapping.
    maps['hot'][:] = b'H'*4096
    maps['hot'].flush()
    handles.pop('hot').close()
    db = sqlite3.connect(src/'sql/db')
    assert db.execute('pragma journal_mode=wal').fetchone()[0] == 'wal'
    db.execute('pragma wal_autocheckpoint=0')
    db.execute('create table t(k)')
    db.commit()


    def mutate():
        for k, f in handles.items():
            if k == 'mapped':
                continue
            before = os.fstat(f.fileno())
            if k == 'append':
                f.seek(0, 2)
            f.write(b'B'*4096)
            if k == 'restored':
                os.utime(f.fileno(), ns=(before.st_atime_ns, before.st_mtime_ns))
            os.fsync(f.fileno())
        for m in maps.values():
            m[:] = b'M'*4096
            if m is not maps['hot']:
                m.flush()
        db.execute('insert into t values(123)')
        db.commit()
        (src/'closed/data').write_bytes(b'C'*4096)
        (src/'sibling/beacon').write_bytes(b'1')
        os.chmod(src/'metadata/data', 0o600)
        sp.run(['xattr','-w','org.restic.silence','changed',src/'metadata/data'], check=True)
    def inventory():
        return {str(f.relative_to(src)): (f.stat().st_ino, hashlib.sha256(f.read_bytes()).hexdigest())
                for f in src.rglob('*') if f.is_file()}
    def close():
        for m in maps.values(): m.close()
        for f in handles.values(): f.close()
        db.close()
    before = inventory()
    a = snapshot()
    mutate()
    if kind == 'burst':
        for i in range(128):
            maps['hot'][:] = bytes([i])*4096
            maps['detached'][:] = bytes([i+1])*4096
            db.execute('insert into t values(?)',(1000+i,))
            db.commit()
    if kind == 'flush':
        for m in maps.values(): m.flush()
    if kind == 'settled': time.sleep(10)
    if kind == 'closed': close()
    def sample():
        found=set()
        probe.use_maximum(3)
        probe.region_query(2)
        for call in (probe.regions,probe.writable_fds):
            buf=(c.c_uint64*16384)()
            n=call(c.c_uint32(src.stat().st_dev),buf,len(buf))
            assert n>=0
            found.update(buf[:n])
        return found
    ids=sample()
    b=snapshot()
    ids.update(sample())
    os.environ["OBSERVED_PATHS"]=json.dumps([str(p.absolute()) for p in src.rglob("*") if p.is_file() and p.stat().st_ino in ids])
    os.environ["SQL_ROWS"]=json.dumps([123]+([i+1000 for i in range(128)] if kind=="burst" else []))
    try:
        pair("writers-"+kind,a,b)
    finally:
        if kind!="closed":close()

if sys.argv[1]=="writers-series":
    errors=[]
    for kind in ("open","settled","flush","burst","closed"):
        result=sp.run([sys.executable,"-u",str(Path(__file__).resolve()),kind])
        if result.returncode:errors.append(kind)
    assert not errors,errors
else:
    trial(sys.argv[1])
