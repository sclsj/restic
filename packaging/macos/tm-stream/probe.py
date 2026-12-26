"""Hosted-only snapshot replication experiment. Never accept a target from the caller."""
import collections
import fcntl
import ctypes as c
import json
import os
from pathlib import Path
import plistlib
import re
import struct
import signal
import subprocess as sp
import sys
import tempfile
import time

if not (__debug__ and sys.platform == "darwin" and os.getuid() == 0 and
        os.getenv("RUNNER_ENVIRONMENT") == "github-hosted" and
        os.getenv("RESTIC_EPHEMERAL_MAC") == "1" and os.getenv("GITHUB_ACTIONS") == "true"
        and os.uname().machine == "arm64"):
    sys.exit("Hosted disposable Apple silicon only")
lab = Path(tempfile.mkdtemp(dir=os.environ["RUNNER_TEMP"])).resolve()
source = Path("/Volumes/DeltaLabSource")
profiles = Path(__file__).resolve().parents[1]/"profiles"
sys.path.insert(0, str(profiles))
import mutations

lib = c.CDLL(None, use_errno=True)
du = "/usr/sbin/diskutil"

assert source.is_mount() and not source.is_symlink()
assert os.getenv("GITHUB_REPOSITORY") == "sclsj/restic"
assert os.getenv("GITHUB_REF") == "refs/heads/test/tm-apfs-path-evidence-20261224"
assert source.stat().st_dev != lab.stat().st_dev



def run(*cmd):
    try:
        return sp.check_output(cmd, timeout=180)
    except sp.CalledProcessError as e:
        print("COMMAND_FAILED", cmd, e.returncode, e.output.decode(errors="replace")[:1000])
        raise


def plist(*cmd):
    return plistlib.loads(run(*cmd))


def info(m):
    return plist(du, "info", "-plist", m)


src = info(source)
assert src["VolumeName"] == source.name and src["MountPoint"] == str(source)
srcdev = src["DeviceIdentifier"]
srccontainer = src["APFSContainerReference"]
assert re.fullmatch(r"disk\d+s\d+", srcdev)
assert srcdev != info("/System/Volumes/Data")["DeviceIdentifier"]
build = run("sw_vers", "-buildVersion").strip()
assert build in (b"24H241", b"25G342")
print("SOURCE", srcdev, srccontainer, src["VolumeUUID"])
def inventory(device):
    items = plist(du, "apfs", "listSnapshots", "-plist", device).get("Snapshots", [])
    return {s["SnapshotUUID"].upper(): s for s in items}


def snapshot():
    before = inventory(source)
    start = time.monotonic()
    fd = os.open(source, os.O_RDONLY | os.O_DIRECTORY)
    try:
        name = ("lab-"+str(time.time_ns())).encode()
        rc = lib.fs_snapshot_create(fd, name, 0)
        if rc:
            print("SNAPSHOT_SYSCALL_ERRNO", c.get_errno())
            if b"[Excluded]" in run("tmutil", "isexcluded", source):
                run("tmutil", "removeexclusion", "-v", source)
            print(run("tmutil", "isexcluded", source).decode())
            print(run("tmutil", "localsnapshot").decode())
    finally:
        os.close(fd)
    after = inventory(source)
    uid, = after.keys()-before.keys()
    print("CAPTURE", after[uid], "wall_s", time.monotonic()-start)
    time.sleep(1.2)
    return after[uid]


def pin(device, snap, label):
    uid = snap["SnapshotUUID"].upper()
    row = inventory(device)[uid]
    assert row["SnapshotName"] == snap["SnapshotName"]
    path = lab/label
    path.mkdir()
    run("/sbin/mount_apfs", "-s", row["SnapshotName"], "-o", "ro,nobrowse", device, path)
    assert path.is_mount() and os.statvfs(path).f_flag & os.ST_RDONLY
    assert inventory(device)[uid]["SnapshotXID"] == row["SnapshotXID"]
    return path


def native(a, b):
    # The fork's same read-only page ABI on this independent, pinned lab volume.
    t = time.monotonic()
    last = cursor = 0
    changed = {}
    for page in range(100):
        ids, tags = (c.c_uint64*1000)(), (c.c_ubyte*1000)()
        req = c.create_string_buffer(struct.pack("=QQIIQQQ", a["SnapshotXID"], b["SnapshotXID"],
            1000, 0, c.addressof(ids), c.addressof(tags), cursor), 48)
        if lib.fsctl(os.fsencode(source), c.c_ulong(0xc0304a10), req, 0):
            print("NO_NATIVE_CONTROL", c.get_errno())
            return None
        count, = struct.unpack_from("=I", req, 20)
        assert count <= 1000
        for j in range(count):
            assert ids[j] > last and tags[j] in (1, 2, 3)
            last = ids[j]
            changed[last] = tags[j]
        if count < 1000:
            print("NATIVE_CONTROL", len(changed), "wall_s", time.monotonic()-t)
            return changed
        new, = struct.unpack_from("=Q", req, 40)
        assert new > cursor
        cursor = new
    sys.exit("Incomplete native control")



import uuid
import resource
import hashlib


def stream(a, b, consumer):
    rows = inventory(source)
    assert a["SnapshotXID"] < b["SnapshotXID"]
    for row in (a, b):
        assert rows[row["SnapshotUUID"].upper()]["SnapshotXID"] == row["SnapshotXID"]
    assert info(source)["VolumeUUID"] == src["VolumeUUID"]
    apfs = c.CDLL("/System/Library/PrivateFrameworks/APFS.framework/Versions/A/APFS")
    prepare, read, finish = (apfs.APFSStreamCreatePrepare, apfs.APFSStreamCreateRead, apfs.APFSStreamCreateFinish)
    prepare.argtypes = [c.c_char_p, c.c_void_p, c.c_void_p, c.c_void_p, c.POINTER(c.c_void_p)]
    read.argtypes = [c.c_void_p, c.c_void_p, c.c_size_t, c.POINTER(c.c_size_t)]
    finish.argtypes = [c.c_void_p]
    finish.restype = None
    handle = c.c_void_p()
    old, new = [uuid.UUID(x["SnapshotUUID"]).bytes for x in (a, b)]
    buf = c.create_string_buffer(4<<20)
    got = c.c_size_t()
    total = calls = 0
    start, cpu = time.monotonic(), time.process_time()
    err = prepare(("/dev/"+srcdev).encode(), old, new, None, c.byref(handle))
    print("PREPARE", hex(err & 0xffffffff), bool(handle))
    assert not err and handle
    try:
        while True:
            got.value = 0
            rc = read(handle, buf, len(buf), c.byref(got))
            assert not rc and got.value <= len(buf), (rc, got.value)
            if not got.value:
                break
            if not total:
                header = buf.raw[:80]
                print("HEADER", header[:57].hex(), "UUID offsets", header.find(old), header.find(new))
                assert header[25:57] == old+new
            total += got.value
            calls += 1
            assert total <= (4<<30)
            consumer(memoryview(buf).cast("B")[:got.value])
    finally:
        finish(handle)
        print("STREAM", total, calls, "wall", time.monotonic()-start, "cpu", time.process_time()-cpu,
              "process_rss", resource.getrusage(0).ru_maxrss)
    assert total > 1024


class Decoder:
    def __init__(self):
        self.tail = bytearray()
        self.counts = collections.Counter()
        self.ranges = collections.defaultdict(list)
        self.keys = collections.Counter()
        self.ids = set()
        self.n = 0

    def feed(self, chunk):
        buf = self.tail
        buf.extend(chunk)
        pos = 0
        while len(buf)-pos >= 21:
            op = buf[pos]
            if op > 14:
                print("UNKNOWN", self.n+pos, op, self.counts, buf[pos:pos+24].hex())
                raise ValueError("unknown operation")
            size = (1,5,18,25,17,1024,141,5,3,21,25,41,25,13,5)[op]
            if op == 1:
                size, = struct.unpack_from("<I",buf,pos+1)
            if op in (7,8):
                k,v = struct.unpack_from("<HH",buf,pos+1)
                size += k + (v if op == 7 else 0)
            if op in (9,13,14):
                size += struct.unpack_from("<I",buf,pos+size-4)[0]
            assert 0 < size <= (1<<20)+1024, (self.n+pos, op, size, self.counts)
            if pos+size > len(buf): break
            if op in (7,8):
                key, = struct.unpack_from("<Q",buf,pos+(5 if op==7 else 3))
                self.keys[op,key>>60]+=1
                self.ids.add(key & ((1<<60)-1))
            if op in (9,10,12):
                oid, offset, length = struct.unpack_from("<QQI" if op==9 else "<QQQ",buf,pos+1)
                self.ranges[oid].append((op,offset,length))
            self.counts[op]+=1
            pos += size
        self.n += pos
        del buf[:pos]

    def report(self):
        print("DECODE", self.n, self.counts, self.keys, "tail",len(self.tail),self.tail[:21].hex())
        print("RANGES", len(self.ranges), "writes",sum(n for rs in self.ranges.values() for op,o,n in rs if op==9))


class NoSampling:
    def region_query(self, *args): return 0
    use_maximum = writable_fds = regions = region_query


assert not (source/"src").exists()
os.chdir(source)
pairs = []
mutations.run("mutation-fuzz-9127", snapshot, lambda *args:pairs.append(args), NoSampling(), lab)
_, a, b = pairs[0]
os.chdir(lab)
dec = Decoder()
try:
    stream(a,b,dec.feed)
finally:
    dec.report()
ids = native(a,b)
left,right = [pin(source, r, label)/"src" for r,label in ((a,"A"),(b,"B"))]
for name in ("control-quiet/data","control-gap/data","sqlite/db-shm","sqlite/db-wal","sparse-punch-0-4096/data"):
    x,y = left/name,right/name
    ino = y.stat().st_ino
    print("WITNESS",name,x.read_bytes()!=y.read_bytes(),ino,ino in ids,ino in dec.ids,dec.ranges.get(ino,[])[:8])
