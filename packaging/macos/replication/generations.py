"""Twenty-four deltas reuse one real index. Loaded by native_matrix on the disposable Mac."""
import mmap
import sqlite3

assert __debug__ and os.environ["GITHUB_ACTIONS"] == "true" and os.environ["RESTIC_EPHEMERAL_MAC"] == "1"
assert os.geteuid() == 0 and Path.cwd().parent == Path("/private/tmp")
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
snaps = [snapshot()]
assert libc.removexattr(os.fsencode(hidden), tag, 0) == 0

def detached(path, offset):
    with path.open("r+b", buffering=0) as stream:
        region = mmap.mmap(stream.fileno(), 0, access=mmap.ACCESS_WRITE, trackfd=False)
    region[offset] ^= 255
    region.flush()
    return region

def frozen(endpoint, p):
    return pins[endpoint["SnapshotUUID"]][1] / str(p.absolute()).lstrip("/")

for step, label in enumerate(labels[1:], 1):
    cycle, stage = divmod(step - 1, 6)
    mappings = []
    changed = []
    if stage == 0:
        original = moving / "source"
        split = moving / "split"
        assert libc.clonefile(os.fsencode(original), os.fsencode(split), 0) == 0
        with split.open("r+b", buffering=0) as stream:
            assert os.pwrite(stream.fileno(), bytes([33 + cycle]), 0) == 1
        os.link(split, alias)
        db.execute("insert into receipts values(?)", (cycle,))
        db.commit()
    elif stage == 1:
        changed = [alias, Path(str(moving / "resource") + suffix)]
        mappings = [detached(p, 16407 + cycle) for p in changed]
    elif stage == 2:
        successor = root / f"tree-{cycle + 1}"
        with alias.open("r+b", buffering=0) as stream:
            moving.rename(successor)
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
        changed = [moving / "survivor", moving / "split", Path(str(root / "resource-alias") + suffix)]
        mappings = [detached(p, 32769 + cycle) for p in changed]
        os.chmod(moving / "source", 0o640 if cycle % 2 else 0o600)
    elif stage == 4:
        alias.unlink()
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
        assert frozen(point, p).read_bytes() != frozen(snaps[-1], p).read_bytes(), (label, p)
    print("GENERATION", label, "cycle", cycle, "stage", stage, "verified_mapped_changes", len(changed), flush=True)
    snaps.append(point)
db.close()
env = {"MATRIX_MOUNTS": str(mounts), "CHAIN_LABELS": labels[1:]}
for label, point in zip(labels, snaps, strict=True):
    env[label + "_NAME"] = point["SnapshotName"]
    env[label + "_UUID"] = point["SnapshotUUID"]
invoke("TestShadowChain", "chain", **env)
