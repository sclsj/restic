"""Compare repeated unflushed edits to both frozen endpoints and a later flush."""
import mmap
import os
from pathlib import Path
import sys

sys.path.insert(0,str(Path(__file__).resolve().parents[1]/"tm-stream"))
from probe import source, lab, snapshot, stream, native, pin, run, Decoder

os.chdir(lab)
root = source/"src"
root.mkdir()
files = [root/("sample-%02d" % i) for i in range(16)]
for p in files:
    p.write_bytes(os.urandom(1 << 20))

def check(label,a,b,expected):
    d = Decoder(save=True)
    n = stream(a,b,d.feed,label)
    assert d.n==n and d.done and not d.tail and not d.flags
    ids = native(a,b)
    assert ids is not None
    x,y = pin(source,a,label+"-A"),pin(source,b,label+"-B")
    lost, changed, noid, different, wrong = [], [], [], [], []
    try:
        for i,p in enumerate(files):
            v,w = [m/"src"/p.name for m in (x,y)]
            oid = w.stat().st_ino
            assert v.stat().st_ino == oid
            first, last = v.read_bytes(),w.read_bytes()
            if first!=last:
                changed.append(i)
                if oid not in ids:
                    noid.append(i)
            if expected[i]!=last:
                different.append(i)
            sid = d.owner_stream.get(oid,oid)
            out=bytearray(first)
            if first != last and not d.ranges.get(sid):
                lost.append(i)
            for op,off,k in d.ranges.get(sid,[]):
                assert off+k<=len(last)
                out[off:off+k] = d.payload[sid,off] if op==9 else bytes(k)
            if out!=last:
                wrong.append(i)
        print("VISIBILITY", label, "changed", changed, "native_negative", noid,
              "pending_at_endpoint", different, "no_range",lost,"bad_patch",wrong)
        return wrong,different
    finally:
        for m in (x,y):
            run("/sbin/umount",m)


errors = []
for cycle in range(3):
    a = snapshot()
    maps = []
    expected = []
    for i,p in enumerate(files):
        with p.open("r+b",buffering=0) as f:
            m = mmap.mmap(f.fileno(),0,access=mmap.ACCESS_WRITE,trackfd=False)
        m[393241] ^= 255
        if i>=8:
            m.flush()
        maps.append(m)
        expected.append(m[:])
    b = snapshot()
    for m in maps:
        m.flush()
        m.close()
    c = snapshot()
    for pair,old,new in (("AB",a,b),("BC",b,c),("AC",a,c)):
        label = "round-%d-%s" % (cycle,pair)
        wrong,different = check(label,old,new,expected)
        if wrong or (pair!="AB" and different):
            errors.append((label,wrong,different))
print("VISIBILITY_FAILURES",errors)
assert not errors
