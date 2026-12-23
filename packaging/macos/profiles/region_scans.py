"""Compare two region iterators on synthetic children. No unrelated processes."""
from native_matrix import runner
import ctypes as c
import os
import errno
from pathlib import Path
import statistics
import subprocess
import sys
import tempfile
import time

probe=c.CDLL(str(runner/"mapping.dylib"))
probe.fixture_start.argtypes=[c.c_int]
probe.fixture_start.restype=c.c_uint64
probe.child_objects.argtypes=[c.c_int,c.c_uint64,c.c_int,c.c_uint32,c.POINTER(c.c_uint64),c.c_int]
os.chdir(tempfile.mkdtemp(dir="/private/tmp",prefix="region-scan-"))
dev=os.stat(".").st_dev
ids=(c.c_uint64*8192)()
code="""
import mmap,sys,os,ctypes as c
data=[]
for name in ['writable','protected','reader','quiet']:
    path=sys.argv[1]+'-'+name
    with open(path,'wb') as f:
        f.write(b'A'*4096)
    if name in ('reader','quiet'):
        with open(path,'rb') as f:
            data.append(mmap.mmap(f.fileno(),0,access=mmap.ACCESS_READ,trackfd=False))
    if name=='quiet':continue
    with open(path,'r+b') as f:
        m=mmap.mmap(f.fileno(),0,access=mmap.ACCESS_WRITE,trackfd=False)
    m[0]=ord('B')
    if name=='reader':
        m.close()
        continue
    if name=='protected':
        assert c.CDLL(None).mprotect(c.c_void_p(c.addressof(c.c_char.from_buffer(m))),c.c_size_t(4096),mmap.PROT_READ)==0
    data.append(m)
print('ready',flush=True)
sys.stdin.readline()
"""
children=[]
try:
    for i in range(32):
        p=subprocess.Popen([sys.executable,"-IBc",code,str(i)],stdin=subprocess.PIPE,stdout=subprocess.PIPE)
        children.append((p,probe.fixture_start(p.pid)))
    for p,start in children:
        assert start>0 and p.stdout.readline()==b"ready\n"
    expected={kind:{os.stat(f"{i}-{kind}").st_ino for i in range(32)} for kind in ("writable","protected","reader","quiet")}
    for policy in [0,2,3]:
        probe.use_maximum(policy)
        for file_only in [0,1,2]:
            probe.region_query(file_only)
            times=[]
            for _ in range(3):
                begin=time.monotonic()
                result=set()
                errors=0
                for p,start in children:
                    n=probe.child_objects(p.pid,start,1,dev,ids,len(ids))
                    if n<0: errors+=1
                    else: result.update(ids[:n])
                times.append(1000*(time.monotonic()-begin))
            print("MODE region policy=%d file_only=%d median_ms=%.3f ids=%d errors=%d"%(policy,file_only,statistics.median(times),len(result),errors),{k:len(v&result) for k,v in expected.items()},flush=True)
            if policy==3:
                assert not errors and all(v <= result for k,v in expected.items() if k!="quiet") and not (expected["quiet"] & result)
            probe.report_tails()
    p,start=children[0]
    def query(mode,at=-1,code=0):
        probe.region_query(mode)
        probe.inject_region_error(at,code)
        n=probe.child_objects(p.pid,start,1,dev,ids,len(ids))
        return n,set(ids[:max(n,0)])
    n,reference=query(0)
    assert n>0
    for pos in [0,1,3]:
        raw,partial=query(1,pos,errno.EINVAL)
        fixed,recovered=query(2,pos,errno.EINVAL)
        print("MODE injected_einval row=%d raw=%d raw_missing=%d checked=%d missing=%d"%(pos,raw,len(reference-partial),fixed,len(reference-recovered)),flush=True)
        assert fixed>0 and reference==recovered
    for code in [errno.EPERM,errno.ESRCH,errno.ENOENT,errno.EIO,0]:
        n,_=query(2,1,code)
        assert n<0,(code,n)
    print("MODE denied=reject exited=reject missing=reject io=reject empty_errno=reject",flush=True)
    probe.report_tails()
finally:
    for p,start in children:p.stdin.close()
    for p,start in children:p.wait(timeout=20)
