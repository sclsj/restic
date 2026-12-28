"""Twenty-four deltas reuse one real index. Loaded by native_matrix on the disposable Mac."""
import mmap
import sqlite3

assert __debug__ and os.environ["GITHUB_ACTIONS"] == "true" and os.environ["RESTIC_EPHEMERAL_MAC"] == "1"
assert os.geteuid() == 0 and Path.cwd().parent == Path("/private/tmp")
# This volume is created for this job, with no replica or unrelated workload.
volume = Path("/Volumes/DeltaLabSource")
def info():
    return plistlib.loads(subprocess.check_output(["/usr/sbin/diskutil","info","-plist",volume]))
assert volume.is_mount() and not volume.is_symlink()
assert volume.stat().st_dev != runner.stat().st_dev
source_info = info()
assert source_info["MountPoint"] == str(volume) and source_info["VolumeName"] == volume.name
assert re.fullmatch(r"disk[0-9]+s[0-9]+",source_info["DeviceIdentifier"])
assert source_info["VolumeUUID"] == os.environ["ROLLING_UUID"]
assert not os.statvfs(volume).f_flag & os.ST_RDONLY
print("ISOLATED",source_info["DeviceIdentifier"],source_info["VolumeUUID"],flush=True)
os.chdir(tempfile.mkdtemp(prefix="rolling-",dir=volume))
data_root=Path("/System/Volumes/Data")
created={}
def inventory(device=volume):
    raw=subprocess.check_output(["/usr/sbin/diskutil","apfs","listSnapshots","-plist",device])
    return {s["SnapshotUUID"]:s for s in plistlib.loads(raw).get("Snapshots",[])}
def snapshot():
    assert info()["VolumeUUID"]==source_info["VolumeUUID"]
    assert os.stat(".").st_dev==volume.stat().st_dev
    assert shutil.disk_usage(runner).free>=8*GiB and shutil.disk_usage(volume).free>=256*MiB
    before=inventory()
    system_before=inventory(data_root)
    print("CAPTURING",len(before),len(system_before),shutil.disk_usage(runner).free,flush=True)
    start=time.monotonic()
    subprocess.run(["/usr/bin/tmutil","localsnapshot"],check=True)
    after=inventory()
    uid,=after.keys()-before.keys()
    item=after[uid]
    stamp=item["SnapshotName"].removeprefix("com.apple.TimeMachine.").removesuffix(".local")
    assert re.fullmatch(r"[0-9-]+",stamp)
    # The hosted snapshot service may create a matching Data snapshot.
    # Track only UUIDs absent before our own invocation with the exact new name.
    extra=[v for k,v in inventory(data_root).items() if k not in system_before and v["SnapshotName"]==item["SnapshotName"]]
    created[uid]=[(volume,item)]+([(data_root,extra[0])] if len(extra)==1 else [])
    mount=mounts/("snap-"+stamp+"-"+uid.upper())
    mount.mkdir(mode=0o700)
    subprocess.run(["/sbin/mount_apfs","-s",item["SnapshotName"],"-o","ro,nobrowse",volume,mount],check=True)
    pins[uid]=(os.open(mount,os.O_RDONLY|os.O_DIRECTORY|os.O_NOFOLLOW),mount)
    assert os.statvfs(mount).f_flag & os.ST_RDONLY and mount.is_mount()
    assert inventory()[uid]["SnapshotXID"]==item["SnapshotXID"]
    print("SNAPSHOT",item["SnapshotXID"],"seconds",round(time.monotonic()-start,3),flush=True)
    time.sleep(1.1)
    return item
def retire(endpoint):
    uid=endpoint["SnapshotUUID"]
    release(uid)
    assert info()["VolumeUUID"]==source_info["VolumeUUID"]
    for device,row in created.pop(uid):
        rid=row["SnapshotUUID"]
        assert re.fullmatch(r"[A-Fa-f0-9-]{36}",rid) and rid not in pins
        current=inventory(device).get(rid)
        if current is None:continue
        assert current["SnapshotName"]==row["SnapshotName"]==endpoint["SnapshotName"]
        assert current["SnapshotXID"]==row["SnapshotXID"]
        print("RETIRE",device,row["SnapshotXID"],flush=True)
        subprocess.run(["/usr/sbin/diskutil","apfs","deleteSnapshot",device,"-uuid",rid],check=True)
        assert rid not in inventory(device)
labels = "ABCDEFGHIJKLMNOPQRSTUVWXY"
root = Path("src")
root.mkdir()
for i in range(64):
    directory = root / f"quiet-{i}"
    directory.mkdir()
    for j in range(16):
        (directory / f"name-{j}").write_bytes(bytes([i, j]))
moving = root / "tree-0"
moving.mkdir()
original = moving / "source"
original.write_bytes(b"A" * 131072)
fork_owner = moving / "resource"
fork_owner.write_bytes(b"normal")
suffix = "/..namedfork/rsrc"
Path(str(fork_owner) + suffix).write_bytes(b"R" * 65536)
os.link(fork_owner, root / "resource-alias")
tag = b"com.apple.metadata:com_apple_backup_excludeItem"
hidden = root / "initially-excluded"
hidden.mkdir()
(hidden / "child").write_bytes(b"recover")
assert libc.setxattr(os.fsencode(hidden), tag, b"1", ctypes.c_size_t(1), 0, 0) == 0
sql = root / "sqlite"
sql.mkdir()
db = sqlite3.connect(sql / "db")
assert db.execute("pragma journal_mode=wal").fetchone()[0] == "wal"
db.execute("pragma wal_autocheckpoint=0")
db.execute("create table t(k)")
db.execute("insert into t values(71)")
db.execute("create table receipts(n primary key)")
db.commit()
alias = root / "alias"
sparse = root / "sparse"
sparse.write_bytes(b"x" * 65536)
# One group exists at seed, the other acquires a fork during the first delta.
cohort = []
for i in range(64):
    q = root / f"quiet-{i}" / "name-0"
    cohort.append(Path(str(q) + suffix))
    if i < 8:
        cohort[-1].write_bytes(b"seed"*16384)
prev = snapshot()
proc = subprocess.Popen([binary, "-test.run", "^TestShadowChain$", "-test.timeout", "6h", "-test.v"],
    env=dict(os.environ, MATRIX_MOUNTS=str(mounts), NATIVE_PHASE="chain", CHAIN_LABELS=labels[1:]),
    stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True, bufsize=1)
def finish_worker():
    if proc.poll() is None:
        proc.kill()
        proc.wait()
atexit.register(finish_worker)
def deliver(letter, snap):
    print("DELIVER",letter,flush=True)
    print(letter, snap["SnapshotName"], snap["SnapshotUUID"], file=proc.stdin, flush=True)
    for line in proc.stdout:
        print(line, end="", flush=True)
        if line.rstrip()=="ADVANCED "+letter:
            if letter in "ABCDEFGHIJKMQUY":
                while not (runner / ("release-"+letter)).exists():
                    time.sleep(.5)
            return
    raise RuntimeError(("worker stopped before acceptance", letter, proc.wait()))
deliver("A", prev)
assert libc.removexattr(os.fsencode(hidden), tag, 0) == 0

def detached(path, offset):
    with path.open("r+b", buffering=0) as stream:
        region = mmap.mmap(stream.fileno(), 0, access=mmap.ACCESS_WRITE, trackfd=False)
    region[offset] ^= 255
    region.flush()
    return region

def frozen(endpoint, p):
    return pins[endpoint["SnapshotUUID"]][1] / p.absolute().relative_to(volume)

for step, label in enumerate(labels[1:], 1):
    print("BEGIN",label,flush=True)
    cycle, stage = divmod(step - 1, 6)
    mappings = []
    changed = []
    if stage == 0:
        if not cycle:
            for f in cohort[8:]:
                f.write_bytes(b"learned!" * 8192)
        # Introduce a new name for an already-learned resource fork.
        os.link(cohort[24 + cycle].parent.parent, moving / f"fork-peer-{cycle}")
        original = moving / "source"
        split = moving / "split"
        assert libc.clonefile(os.fsencode(original), os.fsencode(split), 0) == 0
        with split.open("r+b", buffering=0) as stream:
            assert os.pwrite(stream.fileno(), bytes([33 + cycle]), 0) == 1
        os.link(split, alias)
        db.execute("insert into receipts values(?)", (cycle,))
        db.commit()
    elif stage == 1:
        changed = [alias, Path(str(moving / "resource") + suffix), cohort[cycle], cohort[15 + cycle], Path(str(moving / f"fork-peer-{cycle}") + suffix)]
        mappings = [detached(p, 16407 + cycle) for p in changed]
    elif stage == 2:
        successor = root / f"tree-{cycle + 1}"
        with alias.open("r+b", buffering=0) as stream:
            # Mutate using a directory handle whose original path has gone away.
            fd = os.open(moving, os.O_RDONLY | os.O_DIRECTORY)
            moving.rename(successor)
            try:
                assert libc.clonefileat(fd, b"source", fd, b"relative-copy", 0)==0, ctypes.get_errno()
                os.rename("relative-copy", "relative", src_dir_fd=fd, dst_dir_fd=fd)
                os.link("relative", "other", src_dir_fd=fd, dst_dir_fd=fd)
                os.unlink("relative", dir_fd=fd)
                assert (successor/"other").read_bytes() == (successor/"source").read_bytes()
            finally:
                os.close(fd)
            moving = successor
            replacement = root / "temporary"
            replacement.write_bytes(bytes([cycle]) * 131072)
            replacement.replace(moving / "split")
            assert os.pwrite(stream.fileno(), b"held", 8192) == 4
        assert not alias.samefile(moving / "split")
        os.link(alias, moving / "survivor")
        attr = bytes([65 + cycle]) * (3803 if cycle % 2 else 65536)
        assert libc.setxattr(os.fsencode(moving), b"org.example.generations", attr, ctypes.c_size_t(len(attr)), 0, 0) == 0
        with sparse.open("r+b") as stream:
            stream.truncate(4097)
            stream.seek(131072 + cycle)
            stream.write(b"end")
    elif stage == 3:
        changed = [moving / "other", cohort[32 + cycle], moving / "survivor", moving / "split", Path(str(root / "resource-alias") + suffix)]
        mappings = [detached(p, 32769 + cycle) for p in changed]
        os.chmod(moving / "source", 0o640 if cycle % 2 else 0o600)
    elif stage == 4:
        (moving / "other").unlink()
        alias.unlink()
        # Recreate one learned fork, so a later write cannot rely on its old SID.
        f = cohort[16 + cycle]
        assert libc.removexattr(os.fsencode(f.parent.parent), b"com.apple.ResourceFork", 0)==0, ctypes.get_errno()
        f.write_bytes(b"new!"*16384)
        (moving / "split").unlink()
        (moving / "survivor").rename(moving / "source")
        assert libc.removexattr(os.fsencode(moving), b"org.example.generations", 0) == 0
        db.execute("pragma wal_checkpoint(truncate)").fetchall()
        sparse.write_bytes(bytes([cycle]) * 65536)
    # Stage 5 is intentionally quiet. The forced reference still runs.
    point = snapshot()
    for region in mappings:
        region.close()
    for p in changed:
        assert frozen(point, p).read_bytes() != frozen(prev, p).read_bytes(), (label, p)
    print("GENERATION", label, "cycle", cycle, "stage", stage, "verified_mapped_changes", len(changed), flush=True)
    assert len(pins) == 2
    deliver(label, point)
    retire(prev)
    prev = point
proc.stdin.close()
for line in proc.stdout:
    print(line, end="", flush=True)
assert proc.wait() == 0
retire(prev)
db.close()
