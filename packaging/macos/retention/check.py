"""Observe actual CLI fallback, publication, recovery and restored bytes."""
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import time

if not (__debug__ and sys.platform == "darwin" and os.geteuid() == 0
        and os.environ.get("GITHUB_ACTIONS") == "true"
        and os.environ.get("RESTIC_EPHEMERAL_MAC") == "1"):
    raise SystemExit("disposable hosted Mac required")
binary = Path(sys.argv[1]).resolve()
native = sys.argv[2:] == ["native"]
policy = ["--apfs-native-diff", "--one-file-system"] if native else ["--apfs-snapshot-diff"]
used = "apfs [native]: full directory walk" if native else "apfs [snapshot-diff]"
root = Path(tempfile.mkdtemp(dir="/private/tmp"))
os.chdir(root)
env = dict(PATH=os.environ["PATH"], HOME=str(root), RESTIC_PASSWORD="synthetic-fixture",
           RESTIC_REPOSITORY=str(root/"repo"), RESTIC_CACHE_DIR=str(root/"cache"))


def cli(*args, loss="", fail=False):
    p = subprocess.run([binary, *args], text=True, env=dict(env, SIMULATE_LOSS=loss),
                       stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
    if args[0] == "backup" or p.returncode:
        print(p.stdout)
    assert (p.returncode != 0) == fail, (args[0], p.returncode)
    return p.stdout


def snapshots():
    return {s["id"]: s for s in json.loads(cli("snapshots", "--json"))}


def backup(*extra, **kw):
    time.sleep(2)
    return cli("backup", "--no-scan", "--use-fs-snapshot", *policy,
               "--exclude-tm-excluded=false", "--resume-journal", "test.wal", *extra, "src", **kw)


def cert():
    path, = Path("cache").glob("restic-native-*.enc" if native else "restic-apfs-diff-*.enc")
    return hashlib.sha256(path.read_bytes()).digest()


Path("src/nested").mkdir(parents=True)
Path("src/nested/quiet").write_bytes(b"constant")
edit = Path("src/edit")
edit.write_bytes(b"before")
cli("init")
seed = backup()
name = re.search(r"created local snapshot (\S+) on ", seed)[1]
first, = snapshots()
edit.write_bytes(b"updated")
fallback = backup(loss=name)
assert "INJECTED inventory loss" in fallback and "missing from inventory" in fallback
assert "full read required" in fallback and used not in fallback
assert sorted(re.findall(r"^SOURCE_READ (.+)$", fallback, re.M)) == ["edit", "quiet"]
second, = snapshots().keys() - {first}
cli("restore", second, "--target", "fallback", "--verify")
assert Path("fallback/src/edit").read_bytes() == b"updated"
assert Path("fallback/src/nested/quiet").read_bytes() == b"constant"
print("PASS comparison baseline lost, all source files reread and restored")

edit.write_bytes(b"captured before loss")
published, baseline = snapshots(), cert()
failure = backup(loss="active", fail=True)
assert failure.count("INJECTED inventory loss") == 1
assert used in failure and "full read required" not in failure
assert "SOURCE_READ edit" in failure and "SOURCE_READ quiet" not in failure
assert "source validation before publication" in failure and "missing from inventory" in failure
assert snapshots() == published and cert() == baseline
assert Path("test.wal").stat().st_size and list(root.glob("test.wal.dirs-*"))
print("PASS active loss blocked publication, retained journal and unchanged certificate")
edit.write_bytes(b"later live change")
backup("--require-resume")
third, = snapshots().keys() - published.keys()
cli("restore", third, "--target", "resumed", "--verify")
assert Path("resumed/src/edit").read_bytes() == b"captured before loss"
assert Path("resumed/src/nested/quiet").read_bytes() == b"constant"
assert Path("test.wal").stat().st_size and cert() == baseline
cli("check", "--read-data")
print("PASS required resume restored the frozen source and verified all stored data")
