"""Compare the legacy silent-writer fixtures with real native APFS change IDs."""
from native_matrix import snapshot, binary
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
    b = snapshot()
    after = inventory()
    env = dict(os.environ, NATIVE_PHASE=kind, OLD_NAME=a['SnapshotName'], OLD_UUID=a['SnapshotUUID'],
               NEW_NAME=b['SnapshotName'], NEW_UUID=b['SnapshotUUID'],
               EXPECT_IDS=','.join(str(v[0]) for v in [*before.values(),*after.values()]))
    proc = sp.run([binary,'-test.run','^TestNativeWriterPair$','-test.v','-test.timeout','12m'],
                  text=True,stdout=sp.PIPE,stderr=sp.STDOUT,env=env)
    print(proc.stdout,flush=True)
    if kind != 'closed': close()
    seen = set(map(int,re.findall(r'^RAW (\d+)',proc.stdout,re.M)))
    def read(mode):
        folder=Path(mode)/'src'
        return {str(f.relative_to(folder)):hashlib.sha256(f.read_bytes()).hexdigest()
                for f in folder.rglob('*') if f.is_file()}
    ref = read('forced')
    assert ref and 'sql/db' in ref and 'hot/data' in ref
    bad = proc.returncode != 0
    for name in sorted(before.keys() | ref.keys()):
        inode, old = before.get(name,after.get(name))
        if old != ref.get(name):
            print('COVERAGE',kind,name,'raw_id',inode in seen)
            if inode not in seen: bad=True
    for mode in ('forced','native','walk'):
        got=read(mode)
        diff=sorted(k for k in ref.keys()|got.keys() if got.get(k)!=ref.get(k))
        print('BYTE_DIFF',kind,mode,diff)
        if mode!='walk' and diff: bad=True
        for regen in (False,True):
            dest=Path(tempfile.mkdtemp())/'sql'
            shutil.copytree(Path(mode)/'src/sql',dest)
            if regen: (dest/'db-shm').unlink(missing_ok=True)
            with sqlite3.connect(dest/'db') as check:
                rows=check.execute('select k from t order by k').fetchall()
                ok=check.execute('pragma integrity_check').fetchall()==[('ok',)]
            want=[(123,)]+([(1000+i,) for i in range(128)] if kind=='burst' else [])
            print('SQL',kind,mode,'regenerate',regen,'rows',len(rows),'correct',rows==want,'integrity',ok)
            if mode!='walk' and (not ok or rows!=want): bad=True
    return bad

failed=[]
for repeat in range(2):
    for phase in ('open','settled','flush','burst','closed'):
        try:
            if trial(phase): failed.append((repeat,phase))
        except Exception:
            traceback.print_exc()
            failed.append((repeat,phase))
print('FAILED_CASES',failed)
sys.exit(bool(failed))
