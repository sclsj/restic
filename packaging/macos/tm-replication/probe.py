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
source = Path("/Volumes/TMProbeSource")
profiles = Path(__file__).resolve().parents[1]/"profiles"
sys.path.insert(0, str(profiles))
import mutations

lib = c.CDLL(None, use_errno=True)
du = "/usr/sbin/diskutil"
image = lab/"target.sparseimage"
assert source.is_mount() and not source.is_symlink() and not (source/"src").exists()
assert source.stat().st_dev != lab.stat().st_dev
assert not image.exists() and not Path("/Volumes/LabReplica").exists()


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
run("hdiutil", "create", "-quiet", "-size", "12g", "-type", "SPARSE", "-fs", "APFS",
    "-volname", "LabReplica", image)
attached = plist("hdiutil", "attach", "-owners", "on", "-nobrowse", "-plist", image)
devices = {x.get("dev-entry") for x in attached["system-entities"]}
target = info("/Volumes/LabReplica")
container = target["APFSContainerReference"]
assert container != srccontainer and "/dev/"+target["DeviceIdentifier"] in devices


def replica():
    # Before both destructive destination operations prove exclusive ownership
    # through the current image mapping, physical store and synthesized container.
    mounted, = [x for x in plist("hdiutil", "info", "-plist")["images"]
                if Path(x.get("image-path", "/")).resolve() == image]
    current = {x.get("dev-entry") for x in mounted["system-entities"]}
    box, = [x for x in plist(du, "apfs", "list", "-plist")["Containers"]
            if x["ContainerReference"] == container]
    store, = box["PhysicalStores"]
    dev = "/dev/"+store["DeviceIdentifier"]
    assert dev in current & devices and re.fullmatch(r"/dev/disk\d+s\d+", dev)
    volume, = box["Volumes"]
    dest = volume["DeviceIdentifier"]
    assert re.fullmatch(re.escape(container)+r"s\d+", dest)
    assert dest != srcdev and not volume.get("Roles") and container != info("/System/Volumes/Data")["APFSContainerReference"]
    assert info(source)["VolumeUUID"] == src["VolumeUUID"]
    group, = [g for g in plist(du, "apfs", "list", "-plist")["Containers"]
              if g["ContainerReference"] == srccontainer]
    origin, = [x for x in group["Volumes"] if x["DeviceIdentifier"] == srcdev]
    assert not origin.get("Roles") and not origin.get("VolumeGroupUUID")
    assert not src.get("APFSVolumeGroupUUID")
    print("VERIFIED_IMAGE_TARGET", dest, dev, volume["Name"])
    return "/dev/"+dest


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


def transfer(label, end, previous=None):
    dst = replica()
    args = ["/usr/sbin/asr", "restore", "--source", "/dev/"+srcdev, "--target", dst,
            "--useReplication", "--erase", "--noprompt", "--verbose",
            "--toSnapshot", end["SnapshotUUID"]]
    assert end["SnapshotUUID"].upper() in inventory(source)
    if previous:
        uid = previous["SnapshotUUID"].upper()
        assert uid in inventory(source) and uid in inventory(dst)
        assert end["SnapshotUUID"].upper() not in inventory(dst)
        args.extend(["--fromSnapshot", uid])
    else:
        assert info(dst)["VolumeUUID"] == target["VolumeUUID"] and not inventory(dst)
    print("BEGIN_ASR", label, args)
    start = time.monotonic()
    before = image.stat().st_blocks*512
    proc = sp.Popen(["/usr/bin/time", "-l", *args], cwd=lab, stdin=sp.DEVNULL, start_new_session=True)
    high = before
    check = 15
    while proc.poll() is None:
        elapsed = time.monotonic()-start
        if elapsed > 180:
            print("ASR_TIMEOUT", label, elapsed, flush=True)
            os.killpg(proc.pid, signal.SIGTERM)
            sys.exit("ASR exceeded hosted budget")
        if elapsed > check:
            print("PENDING", label, elapsed, flush=True)
            check += 45
            try:
                samples = sp.check_output(["ps","-ax","-o","pid,ppid,state,etime,time,comm"], timeout=5)
                for line in samples.decode().splitlines():
                    if line.endswith(("/asr", "/time", "/diskmanagementd")): print(line)
            except sp.SubprocessError as e: print("ps", repr(e))
        time.sleep(.2)
        high = max(high, image.stat().st_blocks*512)
    print("ASR", label, "rc", proc.returncode, "wall_s", round(time.monotonic()-start, 3),
          "start_alloc", before, "end_alloc", image.stat().st_blocks*512, "sampled_high", high)
    assert proc.returncode == 0
    dst = replica()
    if not info(dst).get("MountPoint"):
        run(du, "mount", dst)
    assert end["SnapshotUUID"].upper() in inventory(dst)
    return dst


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


def block_map(view, rel):
    # Test-only F_LOG2PHYS_EXT on small non-sparse controls, one query per block.
    p = view/"src"/rel
    assert p.stat().st_size == 65536
    offsets = []
    with p.open("rb") as fd:
        for pos in range(0, 65536, 4096):
            data = fcntl.fcntl(fd, 65, struct.pack("=Iqq", 0, 4096, pos))
            _, length, physical = struct.unpack("=Iqq", data)
            if length < 4096 or physical <= 0:
                raise ValueError("unavailable layout")
            offsets.append(physical)
    return offsets


def compare(phase, a, b):
    assert a["SnapshotXID"] < b["SnapshotXID"]
    os.chdir(lab)
    old = pin(source, a, "sourceA")
    new = pin(source, b, "sourceB")
    changed = native(a, b)
    script = (profiles/"verify_mutations.py").read_text().split("expected=manifest(a)")[0]
    sys.argv = ["verify", old/"src", new/"src", "asr"]
    scope = {}
    exec(compile(script, "manifest", "exec"), scope)
    manifest = scope["manifest"]
    def capture(m):
        start = time.monotonic()
        data = manifest(m/"src")
        print("MANIFEST", m.name, len(data), "wall_s", time.monotonic()-start)
        return data
    left, right = capture(old), capture(new)
    assert left.keys() != right.keys()
    def identity(s):
        return (s.st_ino, s.st_size, s.st_mtime_ns, s.st_ctime_ns)
    controls = {}
    for name in sorted(left.keys() & right.keys()):
        if left[name].get("content") == right[name].get("content") or "content" not in right[name]:
            continue
        x, y = [(root/"src"/name).lstat() for root in (old, new)]
        controls[name] = changed is not None and y.st_ino not in changed, identity(x) == identity(y)
    print("FROZEN_WITNESSES", [k for k,v in controls.items() if all(v)])
    run("/sbin/umount", old)
    run("/sbin/umount", new)
    replica_identity = {}
    def inspect(label, snap, expected, prev=None):
        device = transfer(label, snap, prev)
        row = inventory(device)[snap["SnapshotUUID"].upper()]
        replica_identity[label] = (info(device)["VolumeUUID"], row["SnapshotXID"])
        print("REPLICA", label, snap["SnapshotUUID"], replica_identity[label])
        view = pin(device, snap, label)
        try:
            got = capture(view)
            errors = scope["check"](expected, got)
            print("DIFF", label, len(errors), dict(collections.Counter(
                k for keys in errors.values() for k in keys)))
            for name, fields in errors.items():
                if set(fields)-{"atime","ctime","birth"}:
                    print("DIFFERENCE", label, json.dumps(name), fields)
            if prev:
                prior = "seed" if label == "delta" else "delta"
                retained = inventory(device)[prev["SnapshotUUID"].upper()]
                print("RETAINED", prior, retained)
                assert (info(device)["VolumeUUID"], retained["SnapshotXID"]) == replica_identity[prior]
                earlier = pin(device, prev, "retained-"+prior)
                try:
                    assert capture(earlier) == (left if prior == "seed" else right)
                    for control in ("control-quiet/data", "control-gap/data"):
                        try:
                            x, y = (block_map(root, control) for root in (earlier, view))
                        except (OSError, ValueError) as err:
                            print("NO_MAP", label, control, str(err))
                            continue
                        print("SHARED_BLOCKS", label, control, sum(u==v for u,v in zip(x,y)), len(x))
                finally:
                    run("/sbin/umount", earlier)
            if label == "delta":
                silent = []
                for name,(absent,same) in controls.items():
                    if absent and same:
                        silent.append(name)
                    if absent or name.startswith(("sqlite/", "sparse-punch", "flush-", "control-gap")):
                        print("CONTENT", name, "absent", absent, "same_stat", same,
                              "replicated", got.get(name,{}).get("content") == right[name]["content"])
                print("SILENT_CONTROL", len(silent), "mismatched", sum(
                    got.get(n,{}).get("content") != right[n]["content"] for n in silent))
                assert silent, "no confirmed silent mutation"
            assert inventory(device)[snap["SnapshotUUID"].upper()]["SnapshotName"] == snap["SnapshotName"]
            return errors
        finally:
            run("/sbin/umount", view)
    seed = inspect("seed", a, left)
    fatal = {"type","presence","link","size","target","content"}
    assert not any(set(v)&fatal for v in seed.values()), "base has data errors"
    result = inspect("delta", b, right, a)
    assert not seed and not result, "metadata or data discrepancy"
    print("STRICT_RESULT", len(seed), len(result))
    idle = pin(source, third, "idleSource")
    idle_expected = capture(idle)
    run("/sbin/umount", idle)
    print("IDLE_SOURCE_DIFF", len(scope["check"](right, idle_expected)))
    assert right == idle_expected, "no identical fixture baseline"
    idle_errors = inspect("idle", third, idle_expected, b)
    print("IDLE_RESULT", len(idle_errors))
    assert not idle_errors
    for snap in (a, b, third):
        assert inventory(source)[snap["SnapshotUUID"].upper()]["SnapshotXID"] == snap["SnapshotXID"]
    assert capture(pin(source, a, "recheckA")) == left, "source A changed"
    assert capture(pin(source, b, "recheckB")) == right, "source B changed"
    print("ENDPOINTS_RECHECKED", len(left), len(right))


class NoSampling:
    def region_query(self, *args): return 0
    use_maximum = writable_fds = regions = region_query


os.chdir(source)
# Release writers only after both snapshots. Keep the exact A and B UUIDs.
pairs = []
shots = []
def endpoint():
    current = snapshot()
    shots.append(current)
    if len(shots) == 2:
        # Capture C before any writer gets closed after B. Check frozen equality.
        shots.append(snapshot())
    return current
mutations.run("mutation", endpoint, lambda *args: pairs.append(args), NoSampling(), lab)
pair, = pairs
_, _, third = shots
compare(*pair)
