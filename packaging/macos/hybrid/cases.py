"""Synchronous synthetic writers for the two-endpoint hosted hybrid experiment.

Only the caller creates snapshots or samples this process. No expected paths,
inode sets, or oracle results are sent to the planner.
"""
import ctypes as c
import fcntl
import hashlib
import mmap
import os
from pathlib import Path
import sqlite3
import struct
import sys
import textwrap
from contextlib import ExitStack


def make(kind, src, fixtures):
    src = Path(src)
    if not (__debug__ and sys.platform == "darwin" and os.geteuid() == 0
            and os.getenv("GITHUB_ACTIONS") == "true"
            and os.getenv("RESTIC_EPHEMERAL_MAC") == "1"):
        raise RuntimeError("requires the disposable hosted macOS fixture")
    if src.name != "src" or not src.resolve().is_relative_to("/private/tmp") or os.path.lexists(src):
        raise ValueError(f"need a fresh synthetic src under /private/tmp, got {src}")
    if kind == "mutation":
        return _Mutations(src, Path(fixtures) / "mutations.py")
    if kind == "stress":
        return _Stress(src)
    raise ValueError(kind)


def _mutation_steps(src, fixture):
    # Retain the original 7c7a0a6a workload verbatim through its SQL commit.
    # Replace the four synchronization points *in memory*. Remove the old
    # probe and path-enumeration code entirely, including OBSERVED_PATHS.
    raw = fixture.read_bytes()
    if hashlib.sha256(raw).hexdigest() != "a47426af9bea7850ec6616089c08ed55f0aba9aa34f8401eaa5fb4f32f076550":
        raise ValueError("unexpected mutation fixture; expected 7c7a0a6a")
    original = raw.decode()
    before = original[:original.index("    def sample():")]
    before = before.replace("def run(scenario,snapshot,pair,probe,out):", "def run(scenario,src):")
    before = before.replace('    src=Path("src")\n', "")
    changes = original[original.index("    results={}"):original.index("    ids=sample()")]
    gap = original[original.index('    with (src/"control-gap"'):original.index("    b=snapshot()")]
    # Being suspended at a yield keeps all live mappings, descriptors and the
    # SQLite session in this PID, including across both external samples.
    prefix, work = before.split("    readers=[]\n")
    work += '    yield "seed"\n' + changes + '''
    applied = list(results.values()).count("applied")
    print("MUTATIONS mutation-fuzz-9127 applied", applied, "attempted", len(results), flush=True)
    assert len(results) == 723 and applied >= 722, results
    yield "change"
''' + gap + '''
    try:
        yield "gap_start"
    finally:
        gap.close()
    yield "gap_end"
'''
    body = prefix + "    readers=[]\n    db=None\n    try:\n" + textwrap.indent(work, "    ") + """
    finally:
        for m in list(mappings.values()) + readers:
            m.close()
        for fd in handles:
            os.close(fd)
        if db is not None:
            db.close()
"""
    namespace = {}
    exec(compile(body, str(fixture), "exec"), namespace)
    return namespace["run"]("mutation-fuzz-9127", src)


class _Mutations:
    def __init__(self, src, fixture):
        self.steps = _mutation_steps(src, fixture)

    def _advance(self, phase):
        if next(self.steps) != phase:
            raise RuntimeError(f"wrong fixture phase: {phase}")

    def seed(self):
        self._advance("seed")

    def change(self):
        self._advance("change")

    def gap_start(self):
        self._advance("gap_start")

    def gap_end(self):
        self._advance("gap_end")

    def close(self):
        self.steps.close()


_lib = c.CDLL(None, use_errno=True)
_OFFSETS = (0, 1, 4095, 4096, 4097, 16383, 16384, 16385, 65535, 65536, 65537, 131071)
_HOLES = (0, 4096, 12288, 16384, 65536, 126976)
_PATTERN = bytes(range(256)) * 512


def _call(name, *args):
    if getattr(_lib, name)(*args) < 0:
        err = c.get_errno()
        raise OSError(err, os.strerror(err), name)


def _clone(base, dst):
    _call("clonefile", os.fsencode(base), os.fsencode(dst), 0)


def _fork(path):
    return Path(str(path) + "/..namedfork/rsrc")


def _attr(path, value):
    _call("setxattr", os.fsencode(path), b"org.restic.stress", value, c.c_size_t(len(value)), 0, 0)


def _write(path, offset, payload):
    with path.open("r+b", buffering=0) as stream:
        if os.pwrite(stream.fileno(), payload, offset) != len(payload):
            raise OSError("short synthetic write")


def _mapping(path):
    with path.open("r+b", buffering=0) as stream:
        return mmap.mmap(stream.fileno(), 0, access=mmap.ACCESS_WRITE, trackfd=False)


class _Stress:
    """Adapt indexed/pressure.py and v3/prepare.py to a single pair of pins.

    Independent cohorts cover both pressure transitions. The second cohort
    starts A with the first edits already applied. This exercises the second
    edit shape without claiming a three-snapshot chain.
    """
    def __init__(self, src):
        self.src = src
        self.outside = src.parent / "hybrid-outside"
        self.resources = ExitStack()
        self.held = {}
        self.split = []
        self.gap = None

    def seed(self):
        self.src.mkdir()
        self.outside.mkdir()
        for i in range(32):
            folder = self.src / f"untouched-{i}"
            folder.mkdir()
            for j in range(32):
                (folder / str(j)).write_bytes(bytes([i, j]))
        for edge in (1, 2):
            self._seed_pressure(edge)
            if edge == 2:
                self._pressure(edge, 1)
        self._seed_split()
        self._seed_boundary()
        self._seed_streams()
        sql = self.src / "sqlite"
        sql.mkdir()
        self.db = sqlite3.connect(sql / "db")
        self.resources.callback(self.db.close)
        assert self.db.execute("pragma journal_mode=wal").fetchone()[0] == "wal"
        self.db.execute("pragma wal_autocheckpoint=0")
        self.db.execute("create table t(k)")
        self.db.commit()

    def _seed_pressure(self, edge):
        root = self.src / f"pressure-{edge}"
        root.mkdir()
        for name in ("left", "right", "third", "moved"):
            (root / name).mkdir()
        base, owner = root / "base", root / "fork"
        base.write_bytes(_PATTERN)
        owner.write_bytes(b"base")
        _fork(owner).write_bytes(_PATTERN)
        held = self.held[edge] = {}
        for i in range(12):
            p = root / "left" / str(i)
            _clone(base, p)
            _write(p, 0, bytes([i + 1]))
            os.link(p, root / "right" / str(i))
            q = root / "third" / str(i)
            _clone(owner, q)
            _write(_fork(q), i + 70, b"X")
            os.link(q, root / f"fork-peer-{i}")
            for name, obj in (("data", p), ("fork", _fork(q))):
                held[name, i] = self.resources.enter_context(_mapping(obj))
            _clone(base, root / f"end-{i}")
            _clone(owner, root / f"rend-{i}")
        for i in range(6):
            _clone(base, root / f"sparse-{i}")
        for i, size in enumerate((1, 3790, 3803, 65536)):
            item = root / f"attr-{i}"
            item.write_bytes(b"attr")
            _attr(item, _PATTERN[:size])
        (root / "meta").write_bytes(b"M")
        (root / "moved" / "payload").write_bytes(_PATTERN)
        os.symlink("../base", root / "moved" / "sym")
        (root / "zero").write_bytes(b"")
        (root / "link-out").write_bytes(_PATTERN)
        external = self.outside / f"external-{edge}"
        os.link(root / "link-out", external)
        held["outside", 0] = self.resources.enter_context(_mapping(external))
        for region in held.values():
            region[17001] ^= 1
            region.flush()

    def _pressure(self, edge, step):
        root = self.src / f"pressure-{edge}"
        for (_, i), region in self.held[edge].items():
            region[17001] ^= step + 1
            region[_OFFSETS[i]] ^= 17 + step
            if i % 3 == 0:
                region.flush()
        for i, n in enumerate(_OFFSETS):
            for p in (root / f"end-{i}", _fork(root / f"rend-{i}")):
                if step == 1:
                    with p.open("r+b", buffering=0) as stream:
                        stream.truncate(n)
                        stream.truncate(len(_PATTERN))
                else:
                    _write(p, n, b"W" * min(4097, len(_PATTERN) - n))
                    _write(p, 131071, b"!")
        for i, offset in enumerate(_HOLES):
            p = root / f"sparse-{i}"
            if step == 1:
                with p.open("r+b", buffering=0) as stream:
                    fcntl.fcntl(stream, 99, struct.pack("=IIqq", 0, 0, offset, 4096))
            else:
                _write(p, offset + 17, b"S")
        for i, size in enumerate((65536, 3803, 3790, 1) if step == 1 else (1, 3790, 3803, 65536)):
            _attr(root / f"attr-{i}", bytes([step]) * size)
        os.chmod(root / "meta", 0o640 if step == 1 else 0o600)
        os.chflags(root / "meta", 0x8000 if step == 1 else 0)
        if step == 1:
            (root / "moved").rename(root / "rename")
            (root / "left").rename(root / "swapped")
            (root / "right" / "1").unlink()
            _clone(root / "base", root / "right" / "1")
            (root / "zero").write_bytes(bytes(4096))
            _clone(root / "swapped" / "2", root / "snapshot-child")
        else:
            (root / "rename").rename(root / "moved")
            (root / "swapped").rename(root / "left")
            os.link(root / "left" / "1", root / "new-alias")
            (root / "zero").write_bytes(b"")
            _write(root / "snapshot-child", 3, b"split")

    def _seed_split(self):
        root = self.src / "split"
        root.mkdir()
        base = root / "original"
        base.write_bytes(b"A" * 49152)
        (root / "twins").mkdir()
        (root / "mappings").mkdir()
        os.symlink("original", root / "symlink")
        for i in range(48):
            p = root / "mappings" / str(i)
            _clone(base, p)
            assert p.stat().st_ino != base.stat().st_ino
            os.link(p, root / "twins" / str(i))
            external = self.outside / f"split-{i}"
            os.link(p, external)
            region = self.resources.enter_context(_mapping(external))
            if i % 2 == 0:
                region[100:104] = b"seed"
                region.flush()
            self.split.append(region)

    def _seed_streams(self):
        # The original replication/split.py and edges.py counterexamples.
        # These mappings are first created *after* A, unlike the pressure set.
        root = self.src / "streams"
        root.mkdir()
        self.targets = []
        for name in ("plain", "original", "copy", "shared", "links"):
            folder = root / name
            folder.mkdir()
            p = folder / "base"
            p.write_bytes(os.urandom(1 << 20))
            if name != "plain":
                clone = folder / "clone"
                _clone(p, clone)
                if name != "original":
                    p = clone
                if name != "shared":
                    _write(p, 0, b"split before A")
            if name == "links":
                os.link(p, folder / "other")
            self.targets.append(p.relative_to(self.src))
        forks = root / "forks"
        forks.mkdir()
        for i in range(64):
            folder = forks / f"bucket-{i}"
            folder.mkdir()
            sibling = folder / "sibling"
            sibling.write_bytes(b"same data fork")
            _fork(sibling).write_bytes(bytes([i]) * 131072)
        owner = forks / "file"
        owner.write_bytes(b"unmodified ordinary fork")
        _fork(owner).write_bytes(b"F" * 131072)

    def _seed_boundary(self):
        # The unlinked VM object must not be mistaken for its replacement.
        root = self.src / "boundary"
        root.mkdir()
        for name in ("one", "two"):
            folder = root / name
            folder.mkdir()
            (folder / "data").write_bytes(name.encode() * 32768)
            os.link(folder / "data", folder / "alias")
            os.symlink("data", folder / "target")
            _fork(folder / "data").write_bytes(_PATTERN)
        os.link(root / "one" / "data", self.outside / "swap")
        self.swap = self.resources.enter_context(_mapping(self.outside / "swap"))
        (root / "orphan").write_bytes(_PATTERN)
        self.orphan = self.resources.enter_context(_mapping(root / "orphan"))
        for item in (self.swap, self.orphan):
            item[111] ^= 11
            item.flush()
        # Remove a Time Machine exclusion across freezes. The include-all
        # comparison also checks that the old xattr is actually absent on B.
        (root / "excluded").write_bytes(b"formerly tagged")
        (root / "hidden-tree").mkdir()
        (root / "hidden-tree" / "child").write_bytes(b"read after exclusion removed")
        for marker in (root / "excluded", root / "hidden-tree"):
            _call("setxattr", os.fsencode(marker), b"com.apple.metadata:com_apple_backup_excludeItem",
                  b"excluded", c.c_size_t(8), 0, 0)
        for folder in (root / "outgoing", self.outside / "incoming"):
            folder.mkdir()
            (folder / "same").write_bytes(folder.name.encode())
        for key in ("gap", "gap-fork"):
            p = root / key
            p.write_bytes(_PATTERN)
            if key == "gap-fork":
                _fork(p).write_bytes(_PATTERN)

    def change(self):
        for edge in (1, 2):
            self._pressure(edge, edge)
        root = self.src / "split"
        # Keep a completely stationary group as well as the aliases whose
        # sibling path is replaced. Moving the entire set would mask misses.
        for i, region in enumerate(self.split):
            if i % 3 == 0:
                peer = root / "twins" / str(i)
                peer.unlink()
                peer.write_bytes(b"new inode")
            region[18001:18005] = b"next"
            if i % 4 >= 2:
                region.flush()
        root = self.src / "boundary"
        _call("renamex_np", os.fsencode(root / "one"), os.fsencode(root / "two"), 2)
        (root / "orphan").unlink()
        self.orphan[123] ^= 2
        self.orphan.flush()
        _clone(root / "one" / "data", root / "orphan")
        self.swap[4095:4097] = b"AB"
        self.swap.flush()
        _write(_fork(root / "two" / "data"), 16383, b"visible fork update")
        for marker in (root / "excluded", root / "hidden-tree"):
            _call("removexattr", os.fsencode(marker), b"com.apple.metadata:com_apple_backup_excludeItem", 0)
        (root / "outgoing").rename(self.outside / "outgoing")
        (self.outside / "incoming").rename(root / "incoming")
        for name in self.targets:
            region = self.resources.enter_context(_mapping(self.src / name))
            region[393241] ^= 255
        owner = self.src / "streams/forks/file"
        region = self.resources.enter_context(_mapping(_fork(owner)))
        region[45057] ^= 255
        self.db.execute("insert into t values(71)")
        self.db.commit()

    def gap_start(self):
        root = self.src / "boundary"
        self.gap = ExitStack()
        for path in (root / "gap", _fork(root / "gap-fork")):
            view = self.gap.enter_context(_mapping(path))
            view[17001:17004] = b"gap"

    def gap_end(self):
        if self.gap is not None:
            self.gap.close()
            self.gap = None

    def close(self):
        self.gap_end()
        self.resources.close()

    def validate(self, a, b):
        """After capture, check each claimed transition on the frozen pair."""
        for edge in (1, 2):
            old = a / f"pressure-{edge}"
            new = b / f"pressure-{edge}"
            left, right = ("left", "swapped") if edge == 1 else ("swapped", "left")
            for i in range(12):
                assert (old / left / str(i)).read_bytes() != (new / right / str(i)).read_bytes()
                assert _fork(old / "third" / str(i)).read_bytes() != _fork(new / "third" / str(i)).read_bytes()
                for p in (f"end-{i}", f"rend-{i}"):
                    x, y = old / p, new / p
                    if p.startswith("r"):
                        x, y = _fork(x), _fork(y)
                    assert x.read_bytes() != y.read_bytes(), (edge, p)
            assert (old / "link-out").read_bytes() != (new / "link-out").read_bytes()
            for i, off in enumerate(_HOLES):
                before = (old / f"sparse-{i}").read_bytes()[off:off + 4096]
                after = (new / f"sparse-{i}").read_bytes()[off:off + 4096]
                assert before != after and (after if edge == 1 else before) == bytes(4096)
        for i in range(48):
            name = Path("split") / "mappings" / str(i)
            before = bytearray((a / name).read_bytes())
            assert before[18001:18005] == b"AAAA"
            before[18001:18005] = b"next"
            assert before == (b / name).read_bytes(), name
            peer = b / "split" / "twins" / str(i)
            assert peer.samefile(b / name) == (i % 3 != 0)
        for name in self.targets:
            expected = bytearray((a / name).read_bytes())
            expected[393241] ^= 255
            assert expected == (b / name).read_bytes(), name
        old, new = a / "streams/forks/file", b / "streams/forks/file"
        assert old.read_bytes() == new.read_bytes()
        expected = bytearray(_fork(old).read_bytes())
        expected[45057] ^= 255
        assert expected == _fork(new).read_bytes()
        print("STREAM_WITNESSES mapped=5 forks=65 changed_fork_bytes=1 stat_equal=",
              all(getattr(old.stat(), k) == getattr(new.stat(), k)
                  for k in ("st_ino", "st_size", "st_mtime_ns", "st_ctime_ns")), flush=True)
        assert (b / "boundary/two/data").read_bytes()[4095:4097] == b"AB"
        for p in (b / "boundary/gap", _fork(b / "boundary/gap-fork")):
            assert p.read_bytes()[17001:17004] == b"gap", p
        print("STRESS_WITNESSES pressure_edges=2 data=24 forks=24 outside=2 split=48 "
              "replaced=16 shrink_or_refill=48 sparse=12 gap=2", flush=True)
