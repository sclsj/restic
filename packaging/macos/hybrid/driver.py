"""Paired measurements on a fresh hosted Mac using the same binary and independent APFS clones."""

import writers
import negative
import sparse
import workers
import policy
import cases
import verify as oracle
import ctypes
import json
import os
from pathlib import Path
import plistlib
import re
import shutil
import subprocess
import sys
import time
import secrets
import tempfile
import traceback

assert __debug__ and os.geteuid() == 0 and os.getenv("RESTIC_EPHEMERAL_MAC") == "1"
assert os.getenv("GITHUB_ACTIONS") == "true" and sys.platform == "darwin"
top = Path.cwd()
runner = Path(os.environ["RUNNER_TEMP"]).resolve()
report = runner / "report"
profiles = top / "fixtures/packaging/macos/profiles"
variant = sys.argv[1]
assert variant in ("mutation", "stress", "workers", "negative", "sparse", "extended", "rolling", "policy", "short", "long")
small = variant in ("mutation", "stress", "workers", "negative", "sparse", "extended", "rolling", "policy")
volume = Path("/System/Volumes/Data")
state = Path("/Volumes/ResticV3Bench")
info = plistlib.loads(subprocess.check_output(["diskutil", "info", "-plist", state]))
assert info["VolumeUUID"] == os.environ["STATE_UUID"] and info["MountPoint"] == str(state)
assert state.is_mount() and state.stat().st_dev != volume.stat().st_dev
state = state / "job"
state.mkdir(mode=0o700)
binary = runner / "hybrid"
lib = ctypes.CDLL(str(runner / "meter.dylib"))
sys.path.insert(0, str(profiles))
sys.argv = [str(profiles / "run.py"), "short" if small else variant]
program = (profiles / "run.py").read_text()
assert program.count("    forest = seed(job.guard)") == 1
env = {"__file__": sys.argv[0]}
if small:

    class SmallJob:
        started = time.monotonic()

        def guard(self):
            free = shutil.disk_usage(state).free
            if free < 9 << 30:
                raise RuntimeError("small fixture below 9 GiB free space reserve")
            return free

    job = SmallJob()
    job.guard()
    os.chdir(tempfile.mkdtemp(prefix="measured-", dir="/private/tmp"))
    job.env = dict(PATH=os.environ["PATH"], HOME=os.getcwd(), RESTIC_PASSWORD=secrets.token_hex(24))
else:
    exec(program.split("    forest = seed(job.guard)")[0], env)
    job = env["job"]
from volume import clone

root = Path.cwd()
assert root.parent == Path("/private/tmp") and root.name.startswith("measured-")
src = root / "src"
working = state / "current"
working.mkdir()
base = state / "baseline"
settings = dict(job.env, RESTIC_EPHEMERAL_MAC="1", RUNNER_ENVIRONMENT="github-hosted", RESTIC_CACHE_DIR=str(working / "cache"), RESTIC_REPOSITORY=str(working / "repo"), GOMAXPROCS="4", GOMEMLIMIT="3GiB", TMPDIR=str(state))
args = [
    "backup",
    "--use-fs-snapshot",
    "--apfs-snapshot-volume",
    str(volume),
    "--one-file-system",
    "--resume=false",
    "--no-scan",
    "--apfs-sparse=true",
    "--apfs-clone-dedupe=false",
    "--exclude-tm-excluded=" + str(variant in ("stress", "rolling", "policy")).lower(),
    "--exclude-cloud-files=false",
    "--use-fsevents=false",
    "--apfs-snapshot-diff=false",
    "--storage-profile",
    "none",
    "--compression",
    "auto",
]
if variant == "policy":
    args.extend(policy.OPTIONS)


def emit(event, **fields):
    row = dict(event=event, profile=variant, elapsed=round(time.monotonic() - job.started, 3), free=shutil.disk_usage(state).free, **fields)
    print("BENCH", json.dumps(row), flush=True)
    with (report / "results.jsonl").open("a") as f:
        print(json.dumps(row), file=f)


def disk():
    output = subprocess.check_output(["/usr/sbin/ioreg", "-r", "-c", "IOBlockStorageDriver", "-d", "1", "-l"])
    fields = [re.findall(rb'"Bytes \(' + key + rb'\)"\s*=\s*(\d+)', output) for key in (b"Read", b"Write")]
    assert fields[0] and len(fields[0]) == len(fields[1])
    return [sum(map(int, f)) for f in fields]


def size(path):
    return int(subprocess.check_output(["du", "-sk", path]).split()[0]) * 1024 if path.exists() else 0


def cli(*argv, extra=None, binary=binary):
    return subprocess.check_output([binary, *argv], env=dict(settings, **(extra or {})), text=True)


def timed(mode, command, extra):
    job.stage = mode
    log = report / (mode + ".log")
    before = [size(working / d) for d in ("repo", "cache")]
    emit("START", mode=mode, repo_cache=before)
    start_free = minimum = job.guard()
    d0 = disk()
    start = last = time.monotonic()
    io = (ctypes.c_uint64 * 2)()
    read = written = 0
    with log.open("w") as f:
        proc = subprocess.Popen(command, env=dict(settings, **extra), stdout=f, stderr=subprocess.STDOUT)
        try:
            while True:
                if lib.sample(proc.pid, io) == 0:
                    read = max(read, io[0])
                    written = max(written, io[1])
                pid, status, usage = os.wait4(proc.pid, os.WNOHANG)
                if pid:
                    proc.returncode = os.waitstatus_to_exitcode(status)
                    break
                now = time.monotonic()
                minimum = min(minimum, job.guard())
                if now - last >= 90:
                    emit("RUNNING", mode=mode, seconds=round(now - start), io=[read, written])
                    last = now
                time.sleep(0.1)
        finally:
            if proc.returncode is None:
                proc.terminate()
                proc.wait(timeout=60)
    seconds = time.monotonic() - start
    d1 = disk()
    raw = log.read_text()
    print(raw[-2800:], flush=True)
    after = [size(working / d) for d in ("repo", "cache")]
    emit("MEASURE", mode=mode, rc=proc.returncode, seconds=round(seconds, 3), user=usage.ru_utime, system=usage.ru_stime, peak_rss=usage.ru_maxrss, sampled_io=[read, written], driver_io=[b - a for a, b in zip(d0, d1)], peak_free_drop=start_free - minimum, repo_cache=after)
    assert proc.returncode == 0, mode
    return raw


def records():
    return json.loads(cli("snapshots", "--json"))


pins = {}


def pin(pair):
    name, uid = pair
    assert re.fullmatch(r"[0-9A-Fa-f-]{36}", uid) and name.startswith("com.apple.TimeMachine.")
    current = plistlib.loads(subprocess.check_output(["diskutil", "apfs", "listSnapshots", "-plist", volume]))
    assert [x["SnapshotUUID"] for x in current["Snapshots"] if x["SnapshotName"] == name] == [uid]
    stamp = name.removeprefix("com.apple.TimeMachine.").removesuffix(".local")
    assert re.fullmatch(r"[0-9-]+", stamp)
    parent = Path("/private/var/run/restic-apfs")
    parent.mkdir(mode=0o700, exist_ok=True)
    assert parent.resolve() == parent and parent.stat().st_uid == 0 and parent.stat().st_mode & 0o077 == 0
    m = parent / ("snap-" + stamp + "-" + uid.upper())
    m.mkdir(mode=0o700, exist_ok=True)
    assert not m.is_symlink() and not m.is_mount() and not any(m.iterdir())
    subprocess.run(["/sbin/mount_apfs", "-s", name, "-o", "ro,nobrowse", volume, m], check=True)
    assert m.is_mount() and os.statvfs(m).f_flag & os.ST_RDONLY
    pins[uid] = (os.open(m, os.O_RDONLY), m)
    return m / src.relative_to("/")


def unpin(uid):
    fd, m = pins.pop(uid)
    os.close(fd)
    subprocess.run(["/sbin/umount", m], check=True)


def verify(mode, row, frozen, names):
    out = state / ("restore-" + mode)
    assert not out.exists()
    options = []
    for name in names or []:
        options.extend(["--include", str(src / name)])
    start = time.monotonic()
    emit("RESTORE", mode=mode)
    cli("restore", row["id"], "--target", out, "--sparse" if variant == "sparse" else "--verify", *options)
    emit("COMPARE", mode=mode)
    if small:
        count = oracle.verify(frozen, out / src.relative_to("/"), policy.selected if variant == "policy" else None)
    else:
        count = len(names)
        subprocess.run([sys.executable, top / "packaging/macos/replication/bounded-profiles/verify.py", frozen, out / src.relative_to("/"), mode, *names], check=True)
    assert out.parent == state and not out.is_symlink() and not out.is_mount()
    emit("RELEASE", mode=mode, samples=count)
    shutil.rmtree(out)
    restored = time.monotonic()
    cli("check")
    emit("CHECKED", mode=mode, samples=count, tree=row["tree"], restore_verify_cleanup_s=round(restored - start, 3), check_s=round(time.monotonic() - restored, 3))


def witnesses(frozen):
    names = []
    wide = env["wide"][0]
    for i in range(0, 256, 2):
        pair = [f"{wide}/keep-{j:06d}"[4:] for j in (i, i + 1)]
        if (frozen / pair[0]).stat().st_size <= 2 << 20 and (frozen / pair[0]).samefile(frozen / pair[1]):
            names += pair
        if len(names) == 8:
            break
    assert len(names) >= 4
    per = {}
    for path, shape in env["tree"]:
        if shape.slot == 0:
            continue
        for op, i, name in env["names"](path, shape):
            if op == "removed" or per.get(op, 0) >= 2:
                continue
            if (frozen / name[4:]).stat().st_size <= 2 << 20:
                names.append(name[4:])
                per[op] = per.get(op, 0) + 1
        if len(per) >= 5 and min(per.values()) >= 2:
            break
    assert len(per) >= 4
    print("SAMPLE_CATEGORIES", per, flush=True)
    return names


def capture():
    def inventory():
        blob = subprocess.check_output(["diskutil", "apfs", "listSnapshots", "-plist", volume])
        return {s["SnapshotUUID"]: s["SnapshotName"] for s in plistlib.loads(blob)["Snapshots"]}

    old = inventory()
    start = time.monotonic()
    subprocess.run(["/usr/bin/tmutil", "localsnapshot"], check=True)
    latest = inventory()
    (uid,) = latest.keys() - old.keys()
    emit("CAPTURE", uuid=uid, seconds=time.monotonic() - start)
    return latest[uid], uid


def sample(fixture):
    start = time.monotonic()
    ids = sorted(writers.sample([os.getpid(), *getattr(fixture, "pids", [])], src))
    return ids, time.monotonic() - start


def backup(mode, pair, seed=None):
    extra = dict(PAIR_NAME=pair[0], PAIR_UUID=pair[1])
    if mode == "hybrid":
        extra["HYBRID_INPUT"] = str(state / "evidence.json")
    option = "--force" if mode == "forced" else "--apfs-indexed-replication"
    prior = {x["id"] for x in records()} if seed else set()
    log = timed(mode, [binary, *args, option, src], extra)
    assert "PINNED_CONTROL " + pair[0] + " " + pair[1] in log
    assert "indexed fallback:" not in log
    if mode != "forced":
        stage = "seed" if mode == "seed" else "selective"
        assert "indexed mode=" + stage + " " in log
        assert ("HYBRID native_ids=" in log) == (mode == "hybrid")
        assert ("indexed delta ids=" in log) == (mode == "indexed")
    stats = re.search(r"FS_PROBE opens=(\d+) stats=(\d+) readdir=(\d+) entries=(\d+) cold=(\d+)", log)
    assert stats, mode
    probes = list(map(int, stats.groups()))
    rows = records()
    assert len(rows) == len(prior) + 1
    (row,) = [r for r in rows if r["id"] not in prior]
    assert row["paths"] == [str(src)]
    assert row.get("parent") == (seed["id"] if seed and mode != "forced" else None)
    if mode != "forced":
        assert "indexed committed parent=" + row["id"] + " tree=" + row["tree"] + " source=" + pair[0] + " uuid=" + pair[1] in log
    emit("PUBLISHED", mode=mode, tree=row["tree"], uuid=pair[1], summary=row["summary"], probes=probes)
    return row, probes


# Keep all 129 untouched directories in the long chain and reduce only the extra files used to observe skipped traversal.
cold_files = 512 if variant == "rolling" else 8192


def cold_tree():
    cold = src / "_cold"
    cold.mkdir()
    # The meter sees these names, but the planner never receives a list of quiet paths.
    for i in range(128):
        leaf = cold / str(i)
        leaf.mkdir()
        for j in range(cold_files // 128):
            (leaf / str(j)).write_bytes(bytes((i, j)))


def check_probes(probes):
    full = probes["forced"]
    assert full[4] >= cold_files and full[2] >= 128
    for mode in ("hybrid", "indexed"):
        opens, stats, dirs, entries, observed = probes[mode]
        assert observed == 0 and 0 < dirs < full[2] and opens + stats < full[0] + full[1] and entries < full[3], (mode, probes)


def run():
    fixture = None
    if small:
        if variant in ("workers", "negative"):
            fixture = workers.Workers(src)
        elif variant == "sparse":
            fixture = sparse.Sparse(src)
        else:
            fixture = cases.make(variant, src, profiles)
        fixture.seed()
    else:
        env["seed"](job.guard)
        env["payload"].adapt = None
    cold_tree()
    cli("init")
    start_cursor, store_id = writers.cursor(src)
    a = capture()
    old = pin(a)
    seed, seed_probe = backup("seed", a)
    assert seed_probe[4] >= cold_files
    working.rename(base)
    if small:
        fixture.change()
    else:
        env["mutate"](check=job.guard)
        print("VALIDATED_GENERATOR", env["validate"](), flush=True)
    if variant == "negative":
        partial_before = negative.sample(sys.modules[__name__], fixture)
    before, t1 = sample(fixture)
    if small:
        fixture.gap_start()
    b = capture()
    if small:
        fixture.gap_end()
    after, t2 = sample(fixture)
    if variant == "negative":
        partial_after = negative.sample(sys.modules[__name__], fixture)
    frozen = pin(b)
    assert a[1] != b[1]
    emit("SAMPLED", seconds=t1 + t2, before=len(before), after=len(after))
    (state / "evidence.json").write_text(json.dumps(dict(Old=a[1], New=b[1], Root=str(src), Cursor=start_cursor, Volume=store_id, Before=before, After=after)))
    results = {}
    probes = {}
    errors = []
    # Writers remain active until both selectors and the independent reference have run.
    try:
        modes = ["hybrid", "indexed", "forced"] if variant in ("mutation", "short") else ["indexed", "hybrid", "forced"]
        for mode in modes:
            assert not working.exists()
            shutil.copytree(base, working, copy_function=clone)
            try:
                row, counts = backup(mode, b, seed)
                results[mode] = (row["tree"], row["summary"]["total_files_processed"], row["summary"]["total_bytes_processed"])
                probes[mode] = counts
                verify(mode, row, frozen, None if small else witnesses(frozen))
            except Exception:
                traceback.print_exc()
                errors.append(mode)
            finally:
                assert working.parent == state and working.is_dir() and not working.is_symlink() and not working.is_mount()
                shutil.rmtree(working)
        if variant == "negative" and not errors:
            # Closing a still-mapped writer may emit a late event. Keep the process and its mappings alive during partial-sample replay too.
            assert len(fixture.regions) == 120 and all(not m.closed for m in fixture.regions)
            negative.check(sys.modules[__name__], partial_before, partial_after, b, seed, old, frozen, results["forced"][0])
    finally:
        if small:
            fixture.close()
    if variant == "mutation":
        emit("WITNESSES", historical_and_silent=oracle.check_witnesses(old, frozen))
    elif small:
        fixture.validate(old, frozen)
    else:
        assert results["forced"][1] == env["total"] + 8192
    assert not errors and len(results) == 3 and len(set(results.values())) == 1, (errors, results)
    assert seed["tree"] != results["forced"][0]
    check_probes(probes)
    emit("COMPLETE", a=a[1], b=b[1], results=results, probes=probes)


try:
    if variant in ("extended", "rolling", "policy"):
        import chain

        chain.run(sys.modules[__name__])
    else:
        run()
finally:
    for uid in list(pins):
        unpin(uid)
