"""Hosted ABI test. Only inspect snapshot mounts created by this disposable job."""
from contextlib import ExitStack
import ctypes as c
import hashlib
import json
import os
from pathlib import Path
import plistlib
import struct
import subprocess
import sys
import tempfile
import time

if not (__debug__ and sys.platform == "darwin" and os.geteuid() == 0 and os.getenv("GITHUB_ACTIONS") == "true" and os.getenv("RESTIC_EPHEMERAL_MAC") == "1"):
    raise SystemExit("requires an isolated privileged hosted Mac")
build = subprocess.check_output(["sw_vers", "-buildVersion"], text=True).strip()
if build not in ("24H241", "25G342"):
    raise SystemExit("revalidate the inspection ABI on this new build before running this test")

cli = str(Path(sys.argv[1]).resolve())
root = "/System/Volumes/Data"
U64, U32, U8 = c.c_uint64, c.c_uint32, c.c_uint8

class Page(c.Structure):
    _fields_ = [("older", U64), ("newer", U64), ("cap", U32), ("count", U32),
                ("ids", c.POINTER(U64)), ("kinds", c.POINTER(U8)), ("cursor", U64)]

def inventory():
    raw = subprocess.check_output(["diskutil", "apfs", "listSnapshots", "-plist", root])
    return {row["SnapshotUUID"]: row for row in plistlib.loads(raw)["Snapshots"]}

def freeze(stack, where):
    prev = inventory()
    subprocess.run(["tmutil", "localsnapshot"], check=True)
    rows = inventory()
    key, = rows.keys() - prev.keys()
    row = rows[key]
    where.mkdir()
    subprocess.run(["/sbin/mount_apfs", "-s", row["SnapshotName"], "-o", "ro,nobrowse", root, where], check=True)
    stack.callback(subprocess.run, ["/sbin/umount", where], check=True)
    return row["SnapshotXID"]

def reference(a, b):
    assert a < b and c.sizeof(Page) == 48
    call = c.CDLL(None, use_errno=True).fsctl
    call.argtypes = [c.c_char_p, c.c_ulong, c.c_void_p, c.c_uint]
    digest = hashlib.sha256()
    found = {}
    cursor = 0
    for _ in range(4096):
        ids, kinds = (U64*128)(), (U8*128)()
        page = Page(a, b, 128, 0, ids, kinds, cursor)
        if call(os.fsencode(root), 0xc0304a10, c.byref(page), 0):
            raise OSError(c.get_errno(), "native reference request failed")
        assert page.count <= 128
        for j in range(page.count):
            assert ids[j] > cursor and kinds[j] in (1, 2, 3)
            cursor = ids[j]
            found[cursor] = kinds[j]
            digest.update(struct.pack("<QB", cursor, kinds[j]))
        if page.count < 128:
            return found, digest.hexdigest()
        assert cursor == page.cursor
    raise RuntimeError("page count exceeded")

with tempfile.TemporaryDirectory(dir="/private/tmp") as tmp, ExitStack() as mounts:
    fixture = Path(tmp)
    left, right = fixture/"old", fixture/"new"
    files = [fixture/str(i) for i in range(1501)]
    for f in files:
        f.write_bytes(b"one")
    os.link(files[0], fixture/"alias")
    a = freeze(mounts, left)
    time.sleep(2)
    expected = {files[-1].stat().st_ino: 3}
    files[-1].unlink()
    added = fixture/"new-file"
    added.write_bytes(b"new")
    expected[added.stat().st_ino] = 1
    for f in files[:-1]:
        f.write_bytes(b"two")
        expected[f.stat().st_ino] = 2
    b = freeze(mounts, right)
    command = [cli, "--json", "apfs-snapshots", "diff"]
    out = json.loads(subprocess.check_output([*command, left, right]))
    assert subprocess.run([*command, right, left], capture_output=True).returncode != 0
    assert os.path.ismount(left) and os.path.ismount(right)
    rows, digest = reference(a, b)
    assert all(rows.get(i) == kind for i, kind in expected.items())
    assert len(expected) == 1502 and out["pages"] >= 2 and out["extra_links"] >= 2
    assert (out["earlier_xid"], out["later_xid"]) == (a, b)
    assert out["sequence_sha256"] == digest
    print("NATIVE_INSPECTION", build, "expected", len(expected), "actual", len(rows), "digest", digest)
