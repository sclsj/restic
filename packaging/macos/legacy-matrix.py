"""Real old/new CLI comparison. Only for an ephemeral GitHub-hosted Mac."""
import ctypes
import hashlib
import json
import os
from pathlib import Path
import random
import re
import shutil
import subprocess
import sys
import tempfile
import time

if not (__debug__ and sys.platform == "darwin" and os.geteuid() == 0
        and os.getenv("RESTIC_EPHEMERAL_MAC") == "1"):
    raise SystemExit("only for a privileged disposable macOS runner")

tools = Path(sys.argv[1]).resolve()
case = sys.argv[2]
out = tools / "metrics"
old, new = tools / "old", tools / "new"
root = Path(tempfile.mkdtemp(prefix="matrix-", dir="/private/tmp"))
data = Path("/System/Volumes/Data")
src = Path(tempfile.mkdtemp(prefix="restic-matrix-", dir=data))
os.chdir(root)
os.umask(0o022)
env = dict(PATH=os.environ["PATH"], HOME="/var/root", TZ="UTC", LC_ALL="C",
           RESTIC_REPOSITORY=str(root / "repo"), RESTIC_CACHE_DIR=str(root / "cache"),
           RESTIC_PASSWORD="disposable-legacy-matrix", GOMEMLIMIT="3GiB")
MiB, GiB = 1 << 20, 1 << 30
libc = ctypes.CDLL(None, use_errno=True)
rows = []
started = time.monotonic()


def free():
    return round(shutil.disk_usage(root).free / GiB, 2)


def guard():
    if free() < 7:
        raise RuntimeError("stopping before exhausting runner disk")
    if time.monotonic() - started > 330 * 60:
        raise RuntimeError("stopping before job timeout")


# Budget the old WAL, encrypted repository, COW mutations, copies of changed
# packs retained by later snapshots, a restore and free-space headroom.
# Eight files, rounded down to multiples of four MiB per file.
n, max_gib, factor = {
    "pilot": (20000, .25, 4.5), "minimal": (9000000, 10, 2.3),
    "metadata": (4000000, 19, 2.3), "mixed": (3000000, 16, 2.3),
    "large": (500000, 18, 6.8),
    # Each byte of source needs one byte in the old repository, then
    # a quarter byte each for the append and the new encrypted pack.
    "append": (250000, 30, 2.55),
}[case]
initial_free = free()
while n > 100000 and initial_free - 15 - n * 7000 / GiB < 2 * factor:
    n = n // 20000 * 10000
budget = min(max_gib, (initial_free - 15 - n * 7000 / GiB) / factor)
size = int(budget * 32) * 4 * MiB
assert size >= 4 * MiB
config = dict(case=case, small=n, dense_files=8, dense_bytes_each=size,
              initial_free_gib=initial_free, memory_target="3GiB")
print("CONFIG", json.dumps(config))
(out / "config.json").write_text(json.dumps(config, indent=2))


def save():
    (out / "results.json").write_text(json.dumps(rows, indent=2))
    with (out / "summary.md").open("w") as f:
        print(f"### {case} — {n:,} tiny files + {size * 8 / GiB:.3f} GiB dense", file=f)
        print("|Mode|Observed|Wall s|CPU s|CPU %|Peak MiB|Packed MiB|Reused|Verified|", file=f)
        print("|---|---|---:|---:|---:|---:|---:|---:|---|", file=f)
        for r in rows:
            print("|{mode}|{selected}|{wall}|{cpu}|{cpu_percent}|{rss_mib}|{packed_mib}|{reused}|{verified}|".format(**r), file=f)


def measure(mode, cmd, capture=False):
    guard()
    path = out / (mode + ".log")
    before = free()
    print("START", mode, "free_GiB", before)
    with path.open("w") as f:
        start = time.monotonic()
        p = subprocess.Popen(cmd, env=env, stdout=f, stderr=subprocess.STDOUT)
        last = start
        while True:
            pid, status, usage = os.wait4(p.pid, os.WNOHANG)
            if pid:
                p.returncode = os.waitstatus_to_exitcode(status)
                break
            if capture and not Path("history.wal").exists() and Path("active.wal").exists():
                # Preserve the exact inode before the legacy writer unlinks
                # its own path on success. No binary patches or fake cursors.
                os.link("active.wal", "history.wal")
            if time.monotonic() - last > 60:
                print("RUNNING", mode, round(time.monotonic()-start), "free_GiB", free())
                last = time.monotonic()
                guard()
            time.sleep(.05 if capture and not Path("history.wal").exists() else .2)
    elapsed = time.monotonic() - start
    text = path.read_text()
    print(text[-2000:])
    cpu = usage.ru_utime + usage.ru_stime
    row = dict(mode=mode, selected="error" if p.returncode else mode, wall=round(elapsed, 2),
               cpu=round(cpu, 2), user=round(usage.ru_utime, 2), system=round(usage.ru_stime, 2),
               cpu_percent=round(cpu * 100 / elapsed, 1), rss_mib=round(usage.ru_maxrss / MiB, 1),
               free_before=before, free_after=free(), exit=p.returncode, verified=False,
               packed_mib="-", reused="-")
    rows.append(row)
    save()
    return row, text


def digest(k, prefix="new"):
    return hashlib.sha256(f"{prefix}-{k}".encode()).digest()


def folder(d):
    return src / f"g{d//100:04d}" / f"d{d%100:02d}"


def fill(f, amount, seed):
    rng = random.Random(seed)
    for _ in range(amount // MiB):
        f.write(rng.randbytes(MiB))


def generate():
    for d in range(n // 100):
        path = folder(d)
        path.mkdir(parents=True)
        for j in range(100):
            (path / f"f{j:02d}").write_bytes(digest(100*d+j, "old"))
        if d % 2000 == 1999:
            print("GENERATED", (d+1)*100, "free_GiB", free())
            guard()
    for j in range(8):
        with (src / f"b{j}").open("xb") as f:
            fill(f, size, j)
        guard()
    print("GENERATED", n, "tiny files + dense GiB", size*8/GiB, "free_GiB", free())


def mutate():
    count = 0
    start = time.monotonic()
    if case in ("large", "pilot", "append"):
        for j in range(8):
            path = src / f"b{j}"
            with path.open("r+b") as f:
                if case == "append" or j % 2:
                    f.seek(0, 2)
                    fill(f, size // 4, j+20)
                else:
                    # Overwrite every fourth MiB throughout each even file.
                    rng = random.Random(j+10)
                    for offset in range(0, size, 4*MiB):
                        f.seek(offset)
                        f.write(rng.randbytes(MiB))
            count += 1
    if case not in ("large", "append"):
        for d in range(n // 100):
            path = folder(d)
            edits = 25
            if case == "minimal":
                edits = int(d % 100 == 0)
            elif case in ("mixed", "pilot") and d % 100 < 20:
                edits = 100
            for j in range(edits):
                p = path / f"f{j:02d}"
                val = digest(d*100+j)
                if case == "metadata":
                    if j % 2 == 0:
                        os.chmod(p, 0o600)
                    elif libc.setxattr(os.fsencode(p), b"com.example.matrix", val, 32, 0, 0):
                        raise OSError(ctypes.get_errno(), "xattr")
                elif j % 5 == 0:
                    st = p.stat()
                    p.write_bytes(val)
                    os.utime(p, ns=(st.st_atime_ns, st.st_mtime_ns))
                elif j % 5 == 1:
                    with p.open("ab") as f:
                        f.write(val)
                elif j % 5 == 2:
                    p.rename(str(p)+"-moved")
                elif j % 5 == 3:
                    p.unlink()
                    Path(str(p)+"-added").write_bytes(val)
                else:
                    os.truncate(p, 7)
                count += 1
            if d % 2000 == 1999:
                print("MUTATING", count, "free_GiB", free())
                guard()
    config.update(changed=count, mutation_wall=round(time.monotonic()-start, 2))
    (out / "config.json").write_text(json.dumps(config, indent=2))
    print("CHANGED", count, "free_GiB", free())


def run(*args):
    return subprocess.check_output(args, env=env, text=True)


exclude = ["--exclude-tm-excluded=false", "--exclude", str(data)+"/*", "--exclude", "!"+str(src)]
flags = ["--no-scan", "--use-fs-snapshot", "--one-file-system",
         "--fsevents-autostart=false", *exclude]
verified = set()
problems = []


def verify(row, stage):
    # Compare every distinct fixture subtree. APFS Data root ctime and inode
    # bookkeeping are outside the benchmark, and may vary between snapshots.
    extra = dict(RESTIC_EPHEMERAL_MAC="1", RESTIC_TEST_PASSWORD=env["RESTIC_PASSWORD"],
                 MATRIX_N=str(n), MATRIX_SRC=str(src), MATRIX_SIZE=str(size),
                 MATRIX_ID=row["id"], MATRIX_STAGE=stage, MATRIX_VERIFIED=",".join(verified))
    output = subprocess.run([tools/"oracle", "-test.v", "-test.run", "^TestLegacyMatrixOracle$",
                             "-test.timeout", "40m"], env=dict(env, **extra), text=True,
                            stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
    print(output.stdout[-1500:])
    output.check_returncode()
    subtree = re.search(r"FIXTURE_TREE ([0-9a-f]{64})", output.stdout)[1]
    assert "ORACLE_OK" in output.stdout or subtree in verified
    verified.add(subtree)
    row["subtree"] = subtree
    dst = root / "restore"
    run(new, "restore", row["id"], "--target", dst, "--verify",
        "--include", folder(0), "--include", folder(n//100 - 1))
    for d in (0, n//100 - 1):
        path = folder(d)
        restored = dst / path.relative_to("/")
        assert sorted(os.listdir(path)) == sorted(os.listdir(restored))
        for p in path.iterdir():
            other = restored / p.name
            assert p.read_bytes() == other.read_bytes()
            assert p.stat().st_mode & 0o777 == other.stat().st_mode & 0o777
    shutil.rmtree(dst)
    full = row["mode"] in ("old-full", "historical", "certified")
    run(new, "check", *(["--read-data"] if full else []))
    row.update(verified=True, pack_check="read-data" if full else "structure")
    print("VERIFIED", json.dumps(row))
    save()


def backup(mode, binary, base, options, expected, stage):
    time.sleep(3)
    args = ["--resume-journal", "active.wal"] if not base else ["--resume=false", "--parent", base["id"]]
    clone = "true" if mode == "clone" else "false"
    row, log = measure(mode, [binary, "backup", *flags, *args, "--apfs-clone-dedupe="+clone, *options, data], not base)
    if row["exit"]:
        if mode == "historical" and "historical migration unavailable" in log:
            problems.append("historical replay rejected")
            return row
        raise RuntimeError("backup failed: "+mode)
    snaps = json.loads(run(new, "snapshots", "--json"))
    snap = max(snaps, key=lambda x:x["time"])
    assert len(snaps) == (1 if not base else base["snapshots"]+1)
    assert snap.get("parent") == (base["id"] if base else None)
    summary = snap["summary"]
    assert summary["total_files_processed"] == n+8, summary
    plans = re.findall(r"fsevents \[([^]]+)\]", log)
    reused = re.search(r"fsevents bootstrap: (\d+) files reused", log)
    selected = plans[-1] if plans else ("scan" if base else "full")
    if "historical replay invalidated" in log:
        assert selected == "parent-scan"
        selected = "historical"
    if selected != expected:
        problems.append(f"{mode} selected {selected}")
    row.update(id=snap["id"], parent=snap.get("parent"), snapshots=len(snaps), selected=selected,
               reused=int(reused[1]) if reused else "-", packed_mib=round(summary["data_added_packed"]/MiB, 3),
               summary=summary)
    print("MEASURE", json.dumps(row))
    save()
    verify(row, stage)
    return row


def shelve(label):
    for name in ("repo", "cache"):
        os.rename(name, name+"-"+label)


def checkout(label):
    for name in ("repo", "cache"):
        assert not Path(name).exists()
        subprocess.run(["/bin/cp", "-cR", name+"-"+label, name], check=True)


generate()
run(old, "init")
# Let fixture creation age out of the one-minute conservative lookup window.
time.sleep(65)
base = backup("old-full", old, None, [], "full", "unchanged")
assert not Path("active.wal").exists()
wal = root/"history.wal"
with wal.open() as f:
    for _ in range(3):
        header = json.loads(f.readline())["payload"]["header"]
config.update(wal_bytes=wal.stat().st_size)
mount = root/"pinned"
mount.mkdir()
subprocess.run(["/sbin/mount_apfs", "-s", header["apfs_snapshot_name"], "-o", "ro,nobrowse", data, mount], check=True)
audit, text = measure("audit", [new, "apfs-audit", "--journal", wal, "--mount", mount,
                               "--cache-base", root/"cache", "--max-examples", "3", *exclude])
assert not audit["exit"]
report = json.loads(text)
assert report["Passed"] and report["Matched"] == n+8
audit.update(verified=True, report=report)
save()
shelve("base")
checkout("base")
warm = backup("certify", new, base, ["--use-fsevents", "--fsevents-bootstrap", "--index-cache-size", "512"], "parent-scan", "unchanged")
assert len(list(Path("cache").glob("restic-data-events-*.enc"))) == 1
assert warm["subtree"] == base["subtree"]
shelve("warm")
mutate()
verified.clear()  # Recheck the changed view even if a mode returned the old tree.
# The first four paths share the literal old parent. Certified replay needs
# a successful clean bootstrap first, and shares the same source subtree.
modes = [
    ("old-scan", old, [], "scan"),
    ("new-scan", new, [], "scan"),
    ("bootstrap", new, ["--use-fsevents", "--fsevents-bootstrap"], "parent-scan"),
    ("historical", new, ["--use-fsevents", "--fsevents-bootstrap", "--fsevents-bootstrap-wal", wal], "historical"),
    ("certified", new, ["--use-fsevents", "--index-cache-size", "512"], "disk-history"),
    ("certified-plain", new, ["--use-fsevents", "--index-cache-size", "512", "--no-apfs-metadata-cache"], "disk-history"),
]
if case in ("large", "pilot"):
    modes.append(("clone", new, [], "scan"))
if case in ("metadata", "mixed"):
    modes.append(("reread", new, ["--use-fsevents"], "full-scan-fallback"))
rotation = {"minimal": 0, "large": 1, "metadata": 2, "mixed": 3, "append": 4, "pilot": 0}[case]
modes = modes[rotation:] + modes[:rotation]
for mode, binary, options, expected in modes:
    certified = mode.startswith("certified")
    if case == "append" and free() < size * 2 / GiB + 8:
        raise RuntimeError("insufficient room for a full set of new append packs")
    checkout("warm" if certified else "base")
    backup(mode, binary, warm if certified else base, options, expected, case)
    for name in ("repo", "cache"):
        shutil.rmtree(name)
assert len({r["subtree"] for r in rows if r["mode"] in ("old-scan","new-scan","bootstrap","historical","certified","certified-plain") and r["verified"]}) == 1
assert wal.stat().st_size == config["wal_bytes"]
print("FINISHED", config, "free_GiB", free(), "issues", problems)
assert not problems, problems
