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
import stat
import unicodedata
from meter import measure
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
    for page in range(4096):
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


def stream(a, b, consumer, label="decode"):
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
    def drain():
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
                    header = buf[:80]
                    print("HEADER", header[:57].hex(), "UUID offsets", header.find(old), header.find(new))
                    assert header[25:57] == old+new
                total += got.value
                calls += 1
                assert total <= (128<<30)
                consumer(memoryview(buf).cast("B")[:got.value])
        finally:
            finish(handle)
            print("STREAM", total, calls, "wall", time.monotonic()-start, "cpu", time.process_time()-cpu,
                  "process_rss", resource.getrusage(0).ru_maxrss)
        assert total > 1024
        return total
    return measure(label, drain)


class Decoder:
    def __init__(self, save=False):
        self.crc = 0xffffffff
        self.done = False
        self.save = save
        self.payload = {}
        self.private = {}
        self.owner_stream = {}
        self.key_ids = set()
        self.dirs = set()
        self.inodes = set()
        self.deleted = set()
        self.flags = set()
        self.update = c.CDLL(str(Path(os.environ["RUNNER_TEMP"])/"crc.dylib")).update32c
        self.update.argtypes = [c.c_uint32, c.c_void_p, c.c_size_t]
        self.update.restype = c.c_uint32
        assert self.update(self.crc, b"123456789",9)^0xffffffff == 0xe3069283
        self.tail = bytearray()
        self.counts = collections.Counter()
        self.ranges = collections.defaultdict(list)
        self.keys = collections.Counter()
        self.ids = set()
        self.n = 0

    def feed(self, chunk):
        assert not self.done
        buf = self.tail
        buf.extend(chunk)
        pos = 0
        while len(buf)-pos >= 21:
            op = buf[pos]
            if not self.n+pos:
                assert op == 5 and struct.unpack_from("<I",buf,1)[0] == 0x3b7c312c
            elif op == 5:
                raise ValueError("second header")
            if op > 14 or op == 0:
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
            if op == 6:
                assert pos+size == len(buf)
                wire, crc = struct.unpack_from("<QI",buf,pos+129)
                assert wire == self.n + len(buf)
                self.done = True
            if op not in (2,5,6,7,8,9,10,12):
                self.flags.add(op)
            if op in (7,8):
                key, = struct.unpack_from("<Q",buf,pos+(5 if op==7 else 3))
                self.keys[op,key>>60]+=1
                assert k>=8 and (op==8 or v<=3808)
                kind, oid = key >> 60, key & ((1<<60)-1)
                assert oid
                self.ids.add(oid)
                if kind in (3,4,5,9):
                    self.key_ids.add(oid)
                if kind == 3:
                    if op == 7:
                        assert v >= 16
                        private, = struct.unpack_from("<Q",buf,pos+5+k+8)
                        if private: self.owner_stream[oid]=private
                        if private and private != oid:
                            self.private.setdefault(private,set()).add(oid)
                        self.inodes.add(oid)
                    else:
                        self.deleted.add(oid)
                if kind == 9:
                    self.dirs.add(oid)
                    if op==7 and v>=8:
                        child, = struct.unpack_from("<Q",buf,pos+5+k)
                        self.key_ids.add(child)
            if op in (9,10,12):
                oid, offset, length = struct.unpack_from("<QQI" if op==9 else "<QQQ",buf,pos+1)
                assert oid and length and offset+length <= (1<<63)
                self.ranges[oid].append((op,offset,length))
                if op==9 and self.save:
                    assert (oid,offset) not in self.payload
                    self.payload[oid,offset] = bytes(buf[pos+21:pos+size])
            self.counts[op]+=1
            pos += size
        span = pos - (4 if self.done else 0)
        if span:
            self.crc = self.update(self.crc, c.addressof(c.c_char.from_buffer(buf)), span)
        if self.done:
            print("CHECKSUM",hex(self.crc ^ 0xffffffff),hex(crc))
            assert (self.crc ^ 0xffffffff) == crc
        self.n += pos
        del buf[:pos]

    def candidates(self):
        assert self.done and not self.tail
        return self.key_ids | self.ranges.keys() | {i for owners in self.private.values() for i in owners}

    def report(self):
        print("DECODE", self.n, self.counts, self.keys, "tail",len(self.tail),self.tail[:21].hex())
        print("CATEGORIES",len(self.inodes),len(self.deleted),len(self.dirs),len(self.private),
              "unsupported_ops", sorted(self.flags))
        print("RANGES", len(self.ranges), "writes",sum(n for rs in self.ranges.values() for op,o,n in rs if op==9))


def fsid(m):
    # Darwin arm64 statfs64. Verify the device before trusting the structure.
    buf = c.create_string_buffer(4096)
    assert lib.statfs(os.fsencode(m), buf) == 0
    result = c.create_string_buffer(buf.raw[48:56], 8)
    assert int.from_bytes(result.raw[:4], "little") == m.stat().st_dev & 0xffffffff
    return result


def lookup(fid, oid, opts=None):
    buf = c.create_string_buffer(4096)
    args = (buf, len(buf), fid, c.c_uint64(oid))
    rc = lib.fsgetpath(*args) if opts is None else lib.fsgetpath_ext(*args, opts)
    if rc <= 0:
        raise OSError(c.get_errno(), "lookup")
    return Path(os.fsdecode(buf.value))


def checked_path(m, fid, key, inode):
    p = lookup(fid, key, 0x200)
    if not p.is_relative_to(m) or ".." in p.parts or p.parent.resolve() != p.parent:
        raise ValueError("containment")
    s = p.lstat()
    if s.st_ino != inode or s.st_dev != m.stat().st_dev:
        raise ValueError("identity")
    return p, s


def aliases(m, fid, inode):
    p, st = checked_path(m, fid, inode, inode)
    if stat.S_ISDIR(st.st_mode) or st.st_nlink == 1:
        return {p}, st
    if not stat.S_ISREG(st.st_mode) or not 1 < st.st_nlink <= 512:
        raise ValueError("unsupported-links")
    value = c.c_uint64(inode)
    seen, names = set(), set()
    for _ in range(st.st_nlink + 1):
        if lib.fsctl(os.fsencode(m), c.c_ulong(0xc0084a0a), c.byref(value), 0):
            raise OSError(c.get_errno(), "next-link")
        if value.value == 0:
            if len(names) != st.st_nlink or p not in names:
                raise ValueError("incomplete")
            return names, st
        q, s = checked_path(m, fid, value.value, inode)
        if value.value in seen or q in names or s.st_nlink != st.st_nlink:
            raise ValueError("duplicate")
        seen.add(value.value)
        names.add(q)
    raise ValueError("unterminated")



def discover(dec,mount):
    fid = fsid(mount)
    resolved = {}
    errors = collections.Counter()
    for oid in dec.candidates():
        try:
            paths, st = aliases(mount, fid, oid)
        except (OSError, ValueError, RuntimeError) as exc:
            if str(exc)=="identity": print("ID_MISMATCH",mount.name,oid)
            errors[str(exc) if isinstance(exc,ValueError) else str(getattr(exc,"errno","other"))] += 1
            continue
        for path in paths:
            if path.is_relative_to(mount/"src"):
                name = unicodedata.normalize("NFC",str(path.relative_to(mount/"src")))
                assert name not in resolved or resolved[name] == oid
                resolved[name] = oid
    print("RESOLVE",mount.name,len(resolved),dict(errors), "diagnostic_only")
    return resolved
def moved_children(mounts, found):
    # Expand descendants only for moved directories. Never follow symlinks.
    index = [{v:k for k,v in group.items()} for group in found]
    for oid in index[0].keys() & index[1].keys():
        if index[0][oid] == index[1][oid]: continue
        for i,root in enumerate(mounts):
            q=root/"src"/index[i][oid]
            if not stat.S_ISDIR(q.lstat().st_mode): continue
            print("MOVED_DIR",i,repr(index[i][oid]))
            def failed(e): raise e
            for top,dirs,files in os.walk(q,onerror=failed):
                for name in dirs+files:
                    p=Path(top)/name
                    rel=unicodedata.normalize("NFC",str(p.relative_to(root/"src")))
                    found[i][rel]=p.lstat().st_ino
    return found


def fixture_oracle(a, b, dec):
    old,new = pin(source,a,"A"),pin(source,b,"B")
    ids = native(a,b)
    assert ids is not None
    found = measure("lookup_AB",lambda:[discover(dec,m) for m in (old,new)])
    measure("moved_descendants",lambda:moved_children((old,new),found))
    known_old = {oid:path for path,oid in found[0].items()}
    script = (profiles/"verify_mutations.py").read_text().split("expected=manifest(a)")[0]
    scope = {}
    sys.argv = ["verify", old/"src", new/"src", "stream"]
    exec(compile(script, "manifest", "exec"), scope)
    l, r = measure("forced_manifests_AB",lambda:[scope["manifest"](m/"src") for m in (old,new)])
    differences = scope["check"](l,r)
    print("MANIFEST", len(l),len(r),len(differences),
          dict(collections.Counter(k for fields in differences.values() for k in fields)))
    lost = []
    content = []
    silent = []
    bad = []
    detached = []
    no_inode = []
    renamed = []
    private_ids = []
    for name, fields in differences.items():
        exists = [i for i,rows in enumerate((l,r)) if name in rows]
        if any(name not in found[i] for i in exists): lost.append(name)
        if name not in r or "content" not in r[name] or l.get(name,{}).get("content") == r[name]["content"]:
            continue
        p,q = old/"src"/name,new/"src"/name
        y = q.lstat()
        oid = y.st_ino
        content.append(name)
        assert y.st_size <= 16<<20
        prior = bytearray()
        if "content" in l.get(name,{}):
            x = p.lstat()
            if x.st_ino == oid:
                prior = bytearray(p.read_bytes())
                if (x.st_size,x.st_mtime_ns,x.st_ctime_ns) == (y.st_size,y.st_mtime_ns,y.st_ctime_ns) and oid not in ids:
                    silent.append(name)
        if oid in known_old and known_old[oid] != name:
            oldpath = old/"src"/known_old[oid]
            if stat.S_ISREG(oldpath.lstat().st_mode):
                prior = bytearray(oldpath.read_bytes())
                renamed.append(name)
        if found[1].get(name)!=oid:
            detached.append(name)
        if oid not in dec.inodes:
            no_inode.append(name)
        # Independent test with B EOF as oracle. Never use this as a skip plan.
        # A different stream ID must be resolved through the inode update.
        sid=dec.owner_stream.get(oid,oid)
        if sid!=oid: private_ids.append(name)
        del prior[y.st_size:]
        prior.extend(bytes(y.st_size-len(prior)))
        ranges = dec.ranges.get(sid,[])
        for op,off,n in ranges:
            if off>=y.st_size: continue
            length = min(n,y.st_size-off)
            if op == 9:
                prior[off:off+length] = dec.payload[sid,off][:length]
            elif op in (10, 12):
                prior[off:off+length] = bytes(length)
        matches = hashlib.sha256(prior).hexdigest() == r[name]["content"]
        if not matches: bad.append(name)
        if name in silent or name.startswith(("sparse-punch","clone-","sqlite/","flush-write-held","hardlink-write")) or not matches:
            print("PATCH",repr(name),"silent",name in silent,"inode_op",oid in dec.inodes,"sid_changed",sid!=oid,"ranges",ranges[:5],"ok",matches)
    print("OLD_NAME",len(renamed),"DISTINCT_STREAM",len(private_ids))
    print("COVERAGE",json.dumps(dict(content=len(content),silent=len(silent),no_inode=len(no_inode),
          silent_patched=len(set(silent)-set(bad)),not_resolved=detached[:12],unresolved_count=len(detached),
          patch_failures=len(bad),examples=bad[:20],all_fields_unresolved=len(lost),unresolved_examples=lost[:14])))
    assert len(silent)>0 and not set(silent)&set(bad), "silent byte patch failure"
    return bad,detached,lost


class NoSampling:
    def region_query(self, *args): return 0
    use_maximum = writable_fds = regions = region_query


if __name__=="__main__":
    assert not (source/"src").exists()
    os.chdir(source)
    pairs = []
    mutations.run("mutation-fuzz-9127", snapshot, lambda *args:pairs.append(args), NoSampling(), lab)
    _, a, b = pairs[0]
    os.chdir(lab)
    dec = Decoder(save=True)
    try:
        length = stream(a,b,dec.feed,"decode_and_buffer")
    finally:
        dec.report()
    assert length == dec.n and dec.done and not dec.tail
    bad, detached, lost = fixture_oracle(a, b, dec)
    print("DIAGNOSTIC_ONLY", "unproven_range_or_path", bool(bad or detached or lost or dec.flags))
    assert not (bad or detached or lost or dec.flags), "incomplete as a standalone feed, fallback required"
