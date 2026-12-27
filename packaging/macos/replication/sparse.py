"""Independent sparse byte comparison over the union of both data maps."""
import ctypes as c
import errno
import os
from pathlib import Path
import stat
import sys

lib=c.CDLL(None,use_errno=True)
def attrs(path):
    raw=os.fsencode(path)
    n=lib.listxattr(raw,None,0,1)
    assert n>=0
    if n==0:return {}
    names=c.create_string_buffer(n)
    assert lib.listxattr(raw,names,n,1)==n
    vals={}
    for key in names.raw.rstrip(b"\0").split(b"\0"):
        size=lib.getxattr(raw,key,None,0,0,1)
        assert size>=0
        buf=c.create_string_buffer(size)
        assert lib.getxattr(raw,key,buf,size,0,1)==size
        vals[key]=buf.raw
    return vals

assert __debug__ and os.getenv("RESTIC_EPHEMERAL_MAC")=="1"
a,b=map(Path,sys.argv[1:3])
mode=sys.argv[3]


def ranges(fd,length):
    pos=0
    while pos<length:
        try:
            start=os.lseek(fd,pos,os.SEEK_DATA)
        except OSError as exc:
            if exc.errno==errno.ENXIO:
                break
            raise
        end=os.lseek(fd,start,os.SEEK_HOLE)
        assert pos<=start<end<=length
        yield start,end
        pos=end


def tree(p):
    return {x.relative_to(p) for x in p.rglob("*")}


assert tree(a)==tree(b)
logical=read=files=0
for rel in sorted(tree(a)):
    p,q=a/rel,b/rel
    x,y=p.lstat(),q.lstat()
    assert (x.st_mode,x.st_uid,x.st_gid,x.st_nlink)==(y.st_mode,y.st_uid,y.st_gid,y.st_nlink)
    assert attrs(p)==attrs(q)
    if stat.S_ISDIR(x.st_mode):
        continue
    assert stat.S_ISREG(x.st_mode) and x.st_size==y.st_size
    files+=1
    logical+=x.st_size
    with p.open("rb",buffering=0) as left, q.open("rb",buffering=0) as right:
        l,r=left.fileno(),right.fileno()
        cursor=0
        for start,end in sorted([*ranges(l,x.st_size),*ranges(r,y.st_size)]):
            pos=max(cursor,start)
            while pos<end:
                n=min(1<<20,end-pos)
                before=os.pread(l,n,pos)
                assert len(before)==n and before==os.pread(r,n,pos),(rel,pos)
                read+=n
                pos+=n
            cursor=max(cursor,end)
if os.environ["NATIVE_PHASE"].startswith("2tib-"):
    assert files==64 and logical==2<<40
print("SPARSE_VERIFIED",mode,"files",files,"logical",logical,"bytes_per_side",read)
