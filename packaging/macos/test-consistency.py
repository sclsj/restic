"""Check both directions of Stable 1 compatibility with real synthetic APFS sources."""
import hashlib
import json
import mmap
import os
from pathlib import Path
import shutil
import sqlite3
import subprocess
import sys
import tempfile
import time

if not (__debug__ and sys.platform == "darwin" and os.geteuid() == 0
        and os.environ.get("RESTIC_EPHEMERAL_MAC") == "1"
        and os.environ.get("GITHUB_ACTIONS") == "true"):
    raise SystemExit("Only run on a disposable hosted Mac")

tools = Path(sys.argv[1])
old, new = tools / "stable1", tools / "candidate"
root = Path(tempfile.mkdtemp(dir="/private/tmp"))
data = Path("/System/Volumes/Data")
src = Path(tempfile.mkdtemp(prefix="restic-consistency-", dir=data))
env = dict(PATH=os.environ["PATH"], HOME="/var/root", RESTIC_REPOSITORY=str(root/"repo"),
           RESTIC_PASSWORD="synthetic-local-test", RESTIC_CACHE_DIR=str(root/"cache"))


def run(binary, *args):
    p = subprocess.run([binary, *args], env=env, cwd=root, capture_output=True, text=True)
    if p.returncode:
        print(p.stdout, p.stderr)
        raise RuntimeError((binary.name, args[0], p.returncode))
    return p


def snapshots():
    return {s["id"]: s for s in json.loads(run(new, "snapshots", "--json").stdout)}


def backup(binary, *extra):
    before = snapshots()
    time.sleep(2)
    p = run(binary, "backup", "--no-scan", "--use-fs-snapshot", "--resume=false",
            "--one-file-system", "--exclude-tm-excluded=false", "--exclude", str(data)+"/*",
            "--exclude", "!"+str(src), *extra, data)
    after = snapshots()
    sid, = after.keys() - before.keys()
    print("PUBLISHED", binary.name, extra, sid, after[sid]["tree"])
    return sid, p


def manifest(folder):
    groups, result = {}, {}
    for f in sorted(folder.rglob("*")):
        rel = str(f.relative_to(folder))
        st = f.lstat()
        row = [st.st_mode, st.st_uid, st.st_gid, st.st_mtime_ns]
        if f.is_file():
            row += [groups.setdefault((st.st_dev, st.st_ino), rel), st.st_nlink,
                    hashlib.sha256(f.read_bytes()).hexdigest()]
        if rel == "log":
            row.append(subprocess.check_output(["/usr/bin/xattr", "-p", "org.restic.test", f]))
        result[rel] = row
    return result


def verify(binary, sid, expected, rows):
    dest = Path(tempfile.mkdtemp(dir=root))
    run(binary, "restore", sid, "--target", dest, "--verify")
    folder, = dest.rglob(src.name)
    got = manifest(folder)
    diff = sorted(k for k in expected.keys() | got.keys() if expected.get(k) != got.get(k))
    for name in diff:
        print("DIFF", name, expected.get(name), got.get(name))
    assert not diff, (binary.name, sid, diff)
    for rebuild in (False, True):
        copy = Path(tempfile.mkdtemp(dir=root)) / "sql"
        shutil.copytree(folder/"sql", copy)
        if rebuild:
            (copy/"db-shm").unlink(missing_ok=True)
        db = sqlite3.connect(copy/"db")
        assert db.execute("pragma integrity_check").fetchall() == [("ok",)]
        assert db.execute("select k from t order by k").fetchall() == rows
        db.close()
    print("RESTORED", binary.name, sid, "entries", len(got), "committed", rows)


run(old, "init")
(src/"links").mkdir()
(src/"sql").mkdir()
(src/"mapped").write_bytes(b"A"*16384)
with (src/"mapped").open("r+b", buffering=0) as f:
    hot = mmap.mmap(f.fileno(), 0, access=mmap.ACCESS_WRITE, trackfd=False)
hot[:] = b"H"*len(hot)
hot.flush()
log = (src/"log").open("w+b", buffering=0)
log.write(b"first")
os.link(src/"log", src/"links/alias")
subprocess.run(["/usr/bin/xattr", "-w", "org.restic.test", "original", src/"log"], check=True)
db = sqlite3.connect(src/"sql/db")
assert db.execute("pragma journal_mode=wal").fetchone() == ("wal",)
db.execute("pragma wal_autocheckpoint=0")
db.execute("create table t(k)")
db.commit()
initial = manifest(src)
base, _ = backup(old)
verify(new, base, initial, [])
bootstrap, p = backup(new, "--use-fsevents", "--fsevents-bootstrap", "--json")
assert snapshots()[bootstrap]["parent"] == base
assert any("memory-mapped" in json.loads(line).get("message", "")
           for line in p.stderr.splitlines() if line.startswith("{")), p.stderr
verify(new, bootstrap, initial, [])

# Leave the descriptorless mapping, log and transaction log open across capture.
hot[1:2] = b"X"
hot.flush()
log.write(b"-second")
os.fsync(log.fileno())
subprocess.run(["/usr/bin/xattr", "-w", "org.restic.test", "changed", src/"log"], check=True)
db.execute("insert into t values(123)")
db.commit()
want = manifest(src)
for path in ("mapped", "log", "links/alias", "sql/db-wal"):
    assert want[path] != initial[path], path
forced, p = backup(new, "--force", "--use-fsevents", "--index-cache-size", "64")
assert "fsevents [full-scan-fallback]" in p.stdout and not snapshots()[forced].get("parent")
assert manifest(src) == want, "fixture changed during capture"
for cli in (old, new):
    verify(cli, forced, want, [(123,)])
    run(cli, "check", "--read-data")
    print("CHECK", cli.name, "all packs verified")
if os.getenv("RESTIC_NATIVE_TEST") == "1":
    import re
    (src/"cold").write_bytes(b"quiet")
    (src/"fanout").mkdir()
    for i in range(1100):
        (src/"fanout"/str(i)).write_bytes(b"A")
    seed, first = backup(new, "--apfs-native-diff")
    assert "apfs [native]: full read required" in first.stdout, first.stdout
    for i in range(1100):
        (src/"fanout"/str(i)).write_bytes(b"B")
    hot[5:6] = b"Z"
    db.execute("insert into t values(456)")
    db.commit()
    expected = manifest(src)
    second, result = backup(new, "--apfs-native-diff")
    assert snapshots()[second]["parent"] == seed
    m = re.search(r"apfs \[native\]: full directory walk, (\d+) changed IDs in (\d+) pages", result.stdout)
    assert m and int(m[1]) >= 1100 and int(m[2]) >= 2, (result.stdout, result.stderr)
    print("NATIVE_PAGES", m.groups())
    for cli in (old, new):
        verify(cli, second, expected, [(123,), (456,)])
        run(cli, "check", "--read-data")
    print("PASS native multi-page CLI with live mmap and two-way compatibility")
hot.close()
log.close()
db.close()
