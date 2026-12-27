"""Keep the data edit fixed while growing the unrelated namespace. Hosted only."""
import mmap
import os
from pathlib import Path
import sys

scripts = Path(__file__).resolve().parents[1]
sys.path[:0] = [str(scripts/"tm-stream"), str(scripts/"tm-cost")]
from bench import space
from probe import source, lab, snapshot, stream, Decoder, native, pin, run, measure


def trial(label, p, offset, length):
    a = snapshot()
    if length == 1:
        with p.open("r+b", buffering=0) as f:
            mapped = mmap.mmap(f.fileno(), 0, access=mmap.ACCESS_WRITE, trackfd=False)
        mapped[offset] ^= 255
        b = snapshot()
        mapped.close()
    else:
        with p.open("r+b", buffering=0) as f:
            for i in range(64):
                assert f.write(os.urandom(1 << 20)) == 1 << 20
        b = snapshot()
    before = space()
    for i in range(3):
        d = Decoder()
        n = stream(a, b, d.feed, label+"-pass-"+str(i))
        assert n == d.n and not d.tail and d.done and not d.flags
        oid = p.stat().st_ino
        sid = d.owner_stream.get(oid, oid)
        writes = [(off, size) for op, off, size in d.ranges[sid] if op == 9]
        cursor = offset
        for off, size in sorted(writes):
            if off <= cursor:
                cursor = max(cursor, off+size)
        assert cursor >= offset+length
        print("SCALE", label, i, "wire", n, "witness", sum(k for _,k in writes),
              "inode_update", oid in d.inodes, "total_write",
              sum(k for rs in d.ranges.values() for op, off, k in rs if op == 9))
        del d
    print("SPACE_DELTA", label, before, space())
    ids = measure(label+"-native", lambda:native(a,b))
    assert ids is not None
    old, new = pin(source,a,label+"-A"), pin(source,b,label+"-B")
    try:
        rel = p.relative_to(source)
        x, y = (old/rel).stat(), (new/rel).stat()
        assert x.st_ino == y.st_ino == oid
        same = (x.st_size,x.st_ctime_ns,x.st_mtime_ns)==(y.st_size,y.st_ctime_ns,y.st_mtime_ns)
        first, last = (old/rel).read_bytes(), (new/rel).read_bytes()
        assert first != last and len(first) == len(last)
        if length == 1:
            expect = bytearray(first)
            expect[offset] ^= 255
            assert expect == last
        else:
            assert (old/"src"/"witness").read_bytes() == (new/"src"/"witness").read_bytes()
        print("WITNESS", label, "same_stat", same, "native", oid in ids, "bytes", length)
    finally:
        for path in (old,new):
            run("/sbin/umount",path)


os.chdir(lab)
root = source/"src"
root.mkdir()
p = root/"witness"
p.write_bytes(os.urandom(1<<20))
outside = source/"unselected"
with outside.open("xb") as f:
    for i in range(64):
        f.write(os.urandom(1<<20))
previous = 0
for count in (0, 50000, 400000):
    for i in range(previous, count):
        if not i % 1000:
            group = source/("unselected-%d" % i)
            group.mkdir()
        with (group/str(i)).open("xb"):
            pass
    previous = count
    trial("same-edit-"+str(count),p,393241,1)
trial("outside-only",outside,0,64<<20)
