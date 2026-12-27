"""Can a range without an inode update be assigned to the right clone? Hosted only."""
import ctypes as c
import hashlib
import mmap
import os
from pathlib import Path
import struct
import sys
sys.path.insert(0,str(Path(__file__).resolve().parents[1]/"tm-stream"))
from probe import source, lab, lib, snapshot, stream, native, pin, Decoder, discover, aliases, fsid


def cloneid(p):
    req=struct.pack("=HHIIIII",5,0,0x80000000,0,0,0,0x100)
    buf=c.create_string_buffer(32)
    if lib.getattrlist(os.fsencode(p),req,buf,len(buf),0x21):
        return None
    length,common,vol,dirbits,filebits,fork,identifier=struct.unpack("=6IQ",buf.raw)
    return identifier if length==32 and fork&0x100 else None


def decode(x,y):
    d=Decoder(save=True)
    size=stream(x,y,d.feed,"range-replay")
    d.report()
    assert d.done and d.n==size and not d.tail and not d.flags
    return d


def patch(d,sid,data):
    out=bytearray(data)
    for code,start,n in d.ranges.get(sid,[]):
        assert start+n<=len(out)
        out[start:start+n]=d.payload[sid,start] if code==9 else bytes(n)
    return bytes(out)


os.chdir(source)
root=source/"src"
assert not root.exists()
root.mkdir()
z=snapshot()
cases=[]
maps={}
for case in ("ordinary", "base-split", "clone-split", "still-shared"):
    d=root/case
    d.mkdir()
    p=d/"base"
    p.write_bytes(os.urandom(1<<20))
    if case!="ordinary":
        q=d/"copy"
        assert not lib.clonefile(os.fsencode(p),os.fsencode(q),0)
        if case!="base-split": p=q
        if case!="still-shared":
            with p.open("r+b",buffering=0) as f:
                f.write(b"split before baseline")
    os.link(p,d/"other-name")
    cases.append((case,p.relative_to(root)))
a=snapshot()
for case,name in cases:
    with (root/name).open("r+b",buffering=0) as f:
        m=mmap.mmap(f.fileno(),0,access=mmap.ACCESS_WRITE,trackfd=False)
    m[393241]^=255
    maps[case]=m
b=snapshot()
for m in maps.values(): m.close()
os.chdir(lab)
ab=decode(a,b)
ids=native(a,b)
assert ids is not None
za=decode(z,a)
old,new=pin(source,a,"A"),pin(source,b,"B")
found=discover(ab,new)
hits=misses=0
for case,name in cases:
    p,q=[v/"src"/name for v in (old,new)]
    x,y=p.lstat(),q.lstat()
    before,after=p.read_bytes(),q.read_bytes()
    assert x.st_ino==y.st_ino and before!=after and len(before)==len(after)
    oid=y.st_ino
    base=za.owner_stream[oid]
    sid=ab.owner_stream.get(oid,base)
    try:
        targets,_=aliases(new,fsid(new),sid)
        lookup=q in targets
    except (ValueError,OSError,RuntimeError):
        lookup=False
    current=patch(ab,ab.owner_stream.get(oid,oid),before)==after
    cached=patch(ab,sid,before)==after
    same=(x.st_size,x.st_mtime_ns,x.st_ctime_ns)==(y.st_size,y.st_mtime_ns,y.st_ctime_ns)
    both=all(str(n) in found for n in (name,name.parent/"other-name"))
    print("OWNER",case,"inode",oid,"previous_private",base,"current_private",ab.owner_stream.get(oid),
          "clone_ids",cloneid(p),cloneid(q),"same_stat",same,"native",oid in ids,
          "direct_paths",both,"lookup_sid",lookup,"direct_patch",current,"cached_patch",cached,
          "ranges",ab.ranges.get(sid))
    if current and both: hits+=1
    else: misses+=1
    assert cached and (new/"src"/case/"other-name").read_bytes()==after
print("OWNER_TOTAL","direct",hits,"requires_prior",misses,"cached",len(cases))
