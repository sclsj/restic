"""Disposable GitHub runner preflight for the native APFS benchmark."""
import ctypes as c
import os
from pathlib import Path
import plistlib
import subprocess
import tempfile
import time

if not __debug__ or os.getenv("GITHUB_ACTIONS") != "true" or os.getenv("RESTIC_EPHEMERAL_MAC") != "1" or os.getuid() != 0:
    raise SystemExit("disposable privileged hosted Mac required")
root = "/System/Volumes/Data"
lib = c.CDLL(None, use_errno=True)
U64, U32, U8 = c.c_uint64, c.c_uint32, c.c_uint8

class Page(c.Structure):
    _fields_ = [("old", U64), ("new", U64), ("capacity", U32), ("count", U32),
                ("ids", c.POINTER(U64)), ("kinds", c.POINTER(U8)), ("cursor", U64)]

assert c.sizeof(Page) == 48 and Page.cursor.offset == 40
lib.fsctl.argtypes = [c.c_char_p, c.c_ulong, c.c_void_p, c.c_uint]

def snapshots():
    raw = subprocess.check_output(["/usr/sbin/diskutil", "apfs", "listSnapshots", "-plist", root])
    return {s["SnapshotUUID"]: s["SnapshotXID"] for s in plistlib.loads(raw)["Snapshots"]}

def snap():
    before = snapshots()
    subprocess.run(["/usr/bin/tmutil","localsnapshot"], check=True)
    after = snapshots()
    added, = after.keys()-before.keys()
    return after[added]

def compare(a,b):
    cursor = 0
    rows = {}
    pages = 0
    started = time.monotonic()
    while True:
        ids, kinds = (U64*1000)(), (U8*1000)()
        q = Page(a,b,1000,0,ids,kinds,cursor)
        if lib.fsctl(root.encode(),0xc0304a10,c.byref(q),0):
            err = c.get_errno()
            raise OSError(err,os.strerror(err))
        pages += 1
        assert q.count<=1000 and pages<1000
        for i in range(q.count):
            assert kinds[i] in (1,2,3) and ids[i]>cursor
            rows[ids[i]]=kinds[i]
            cursor=ids[i]
        if q.count<1000:
            break
        assert q.cursor==cursor
    print("PROBE seconds=%.3f objects=%d pages=%d"%(time.monotonic()-started,len(rows),pages), flush=True)
    return rows

with tempfile.TemporaryDirectory(dir="/private/tmp") as tmp:
    os.chdir(tmp)
    assert os.stat(".").st_dev==os.stat(root).st_dev
    for i in range(10000):
        Path(str(i)).write_bytes(b"a"*32)
    os.link("0","alias")
    a=snap()
    time.sleep(2)
    old=os.stat("9999").st_ino
    os.unlink("9999")
    Path("added").write_bytes(b"new")
    expected={old:3,os.stat("added").st_ino:1}
    with open("0","r+b") as held:
        held.write(b"b"*32)
        held.flush()
        os.fsync(held.fileno())
        for i in range(1,1500):
            Path(str(i)).write_bytes(b"b"*32)
        for i in range(1500):
            expected[os.stat(str(i)).st_ino]=2
        b=snap()
        assert b>a
        rows=compare(a,b)
        misses=sum(rows.get(k)!=v for k,v in expected.items())
        print("PROBE fixture_objects=%d misses=%d held=%s"%(len(expected),misses,rows.get(os.stat("0").st_ino)))
        assert misses==0
    os.chdir("/private/tmp")
