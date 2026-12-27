"""Source-only diagnostic benchmarks. No archive or production skip decision."""
import os
import sys
import stat
import struct
import json
import hashlib
import subprocess as sp
import time
import shutil
from collections import Counter
from pathlib import Path
sys.path.insert(0,str(Path(__file__).resolve().parents[1]/"tm-stream"))
from probe import (source, src, srcdev, lab, profiles, stream, snapshot, native,
                   pin, inventory, info, run, measure, Decoder, discover)

MiB = 1<<20


def space():
    row = info(source)
    import plistlib
    boxes=plistlib.loads(run("/usr/sbin/diskutil","apfs","list","-plist"))["Containers"]
    volume, = [v for box in boxes for v in box["Volumes"] if v["DeviceIdentifier"]==srcdev]
    return {"used":volume.get("CapacityInUse"), "container_free":row.get("APFSContainerFree"),
            "source_free":shutil.disk_usage(source).free}


def walk(root, read):
    sums = Counter()
    digest = hashlib.sha256()
    def failed(exc):
        raise exc
    for top, dirs, files in os.walk(root,onerror=failed):
        sums["dirs"] += 1
        for name in files:
            path = os.path.join(top,name)
            if not stat.S_ISREG(os.lstat(path).st_mode):
                continue
            sums["regular"] += 1
            if read:
                with open(path,"rb",buffering=0) as f:
                    while block := f.read(MiB):
                        digest.update(block)
                        sums["logical_read"] += len(block)
    print("CENSUS",dict(sums),digest.hexdigest())


def compare(a,b,dec):
    # Independent forced byte census. No content from the stream authorizes a skip.
    errors = []
    totals = Counter()
    seen = set()
    def failed(exc):
        raise exc
    for base, dirs, files in os.walk(b,onerror=failed):
        for name in files:
            q = Path(base)/name
            new = q.lstat()
            if not stat.S_ISREG(new.st_mode):
                continue
            p = a/q.relative_to(b)
            try: old = p.lstat()
            except FileNotFoundError: old = None
            same = old and old.st_ino==new.st_ino and stat.S_ISREG(old.st_mode)
            totals["regular_B"]+=1
            oid = new.st_ino
            ranges = sorted(dec.ranges.get(oid,()),key=lambda rec:rec[1])
            ids = dec.key_ids
            if oid in seen:
                totals["additional_aliases"]+=1
                continue
            seen.add(oid)
            # An added file or replacement needs the data from scratch.
            # A hole beyond the old EOF reads as zero. EOF is supplied by B.
            changed = not same or old.st_size!=new.st_size
            position = 0
            miss = False
            index = 0
            before = p.open("rb",buffering=0) if same else None
            try:
                with q.open("rb",buffering=0) as now:
                    while data := now.read(MiB):
                        left = before.read(len(data)) if before else b""
                        totals["B_bytes"]+=len(data)
                        totals["A_bytes"]+=len(left)
                        left = left.ljust(len(data),b"\0")
                        if left != data:
                            changed = True
                            cursor = 0
                            while index < len(ranges):
                                op,start,n = ranges[index]
                                if start>=position+len(data): break
                                lo,hi = max(start-position,0),min(start+n-position,len(data))
                                if left[cursor:lo] != data[cursor:lo]: miss=True
                                if op in (10,12) and hi>lo and any(data[lo:hi]): miss=True
                                cursor=max(cursor,hi)
                                if start+n>position+len(data): break
                                index+=1
                            if data[cursor:]!=left[cursor:]: miss=True
                        position += len(data)
            finally:
                if before: before.close()
            if changed:
                totals["new_or_changed_regular_ids"]+=1
                if oid not in ids and not ranges: totals["no_direct_id"]+=1
            if miss:
                totals["byte_gap"]+=1
                if len(errors)<5: errors.append([str(q.relative_to(b)),ranges[:8]])
    print("FORCED_RANGE_AUDIT",dict(totals),errors)
    return totals


def worker(action, label, a, b, mode):
    assert info(source)["VolumeUUID"] == src["VolumeUUID"]
    if action=="drain":
        stream(a,b,lambda chunk:None,label+"-drain")
        return
    if action=="index":
        dec = Decoder()
        total = stream(a,b,dec.feed,label+"-index")
        dec.report()
        assert total==dec.n and not dec.tail and dec.done
        print("PAYLOAD",label,"total",total,"by_op",
              {op:sum(n for rs in dec.ranges.values() for kind,off,n in rs if op==kind)
               for op in (9,10,12)})
        if mode=="resolve":
            x,y = pin(source,a,"A"),pin(source,b,"B")
            try:
                for m in (x,y):
                    measure(label+"-lookup-"+m.name,lambda:len(discover(dec,m)))
            finally:
                for m in (x,y): run("/sbin/umount",m)
        return
    if action=="native":
        measure(label+"-native",lambda:native(a,b))
        return
    if action in ("walk","reread"):
        m = pin(source,b,"view")
        try:
            measure(label+"-"+action,lambda:walk(m/"src",action=="reread"))
        finally: run("/sbin/umount",m)
        return
    assert action=="audit"
    dec = Decoder()
    total = stream(a,b,dec.feed,label+"-replay")
    assert total==dec.n and not dec.tail and dec.done
    x,y = pin(source,a,"A"),pin(source,b,"B")
    try:
        totals=measure(label+"-forced-range-census",lambda:compare(x/"src",y/"src",dec))
    finally:
        for m in (x,y): run("/sbin/umount",m)
    assert not totals["byte_gap"] and not totals["no_direct_id"] and not dec.flags, "unproved coverage"


def pair(label,a,b,mode,actions):
    assert a["SnapshotXID"]<b["SnapshotXID"]
    timings = []
    for action in actions:
        before = space()
        then = time.monotonic()
        sp.run([sys.executable,"-B","-u",__file__,"worker",action,label,
                json.dumps(a),json.dumps(b),mode],check=True,timeout=2400)
        timings.append((action,round(time.monotonic()-then,4)))
        after = space()
        print("PROCESS",label,*timings[-1],"space",before,after,flush=True)
        rows=inventory(source)
        for item in (a,b):
            assert rows[item["SnapshotUUID"].upper()]["SnapshotXID"]==item["SnapshotXID"]


def bench(profile):
    assert not (source/"src").exists()
    os.chdir(source)
    if profile=="blocks":
        root=source/"src"
        root.mkdir()
        path=root/"dense"
        with path.open("xb") as f:
            for _ in range(256):
                f.write(os.urandom(MiB))
        a=snapshot()
        q=snapshot()
        with path.open("r+b",buffering=0) as f:
            f.seek(117*MiB+31)
            v=f.read(1)[0]
            f.seek(-1,1)
            f.write(bytes([v^255]))
        b=snapshot()
        with path.open("r+b",buffering=0) as f:
            f.seek(128*MiB)
            for _ in range(64):
                f.write(os.urandom(MiB))
        d=snapshot()
        os.chdir(lab)
        for label,old,new in [("unchanged",a,q),("one-byte",q,b),("64MiB",b,d)]:
            pair(label,old,new,"resolve",["drain","index","walk","reread","native","audit"])
        return
    from generator import make
    print("FREE",shutil.disk_usage(source),space())
    seed,edit=make(profile,profiles,source)
    measure("seed",seed)
    print("SEED_SPACE",space())
    a=snapshot()
    measure("edit",edit)
    print("EDIT_SPACE",space())
    b=snapshot()
    q=snapshot()
    os.chdir(lab)
    pair(profile,a,b,"resolve",["drain","index","native","walk","reread","audit"])
    pair(profile+"-quiet",b,q,"resolve",["drain","index","native"])


if __name__=="__main__":
    if sys.argv[1]=="worker":
        worker(sys.argv[2],sys.argv[3],json.loads(sys.argv[4]),json.loads(sys.argv[5]),sys.argv[6])
    else:
        bench(sys.argv[1])
