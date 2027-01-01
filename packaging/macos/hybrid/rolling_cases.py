"""Replay the eight rolling deltas with actual independent incremental repositories."""

import ctypes
import hashlib
import mmap
import os
from pathlib import Path
import sqlite3
import textwrap

from cases import _Stress
from workers import guard


class Rolling:
    steps = 8

    def __init__(self, src):
        guard()
        self.src = src
        self.stress = _Stress(src)
        folder = Path(__file__).resolve().parent
        raw = (folder.parent / "replication/rolling.py").read_bytes()
        assert hashlib.sha256(raw).hexdigest() == "5cb02cbdeeb14f092db8ce395ce79caba6d19a884728f3c1813142e469d905e8"
        source = raw.decode()
        self.setup = source[source.index('root = Path("src")') : source.index("prev = snapshot()")].replace('root = Path("src")', "root = src")
        self.setup += source[source.index("def detached(") : source.index("def frozen(")]
        self.advance = textwrap.dedent(source[source.index("    cycle, stage = divmod") : source.index("    point = snapshot()")])
        libc = ctypes.CDLL(None, use_errno=True)
        self.ns = dict(src=src, Path=Path, os=os, ctypes=ctypes, libc=libc, mmap=mmap, sqlite3=sqlite3)
        self.swaps = dict(root=src, source=src.parent, c=ctypes, os=os, lib=libc)
        self.shuffle = (folder / "swaps.py").read_text()
        self.words = [(18001, b"next"), (35001, b"last"), (2222, b"late")]

    def seed(self):
        assert not self.src.exists()
        exec(self.setup, self.ns)
        exec(self.shuffle, self.swaps)
        self.stress.outside.mkdir()
        self.stress._seed_split()
        self.stress._seed_pressure(1)

    def change(self, step):
        if step == 1:
            exec("assert libc.removexattr(os.fsencode(hidden), tag, 0) == 0", self.ns)
        self.ns["step"] = step
        exec(self.advance, self.ns)
        if step <= 2:
            self.swaps["shuffle"](step)
            self.stress._pressure(1, step)
        if step == 2:
            split = self.src / "split"
            (split / "mappings").rename(split / "moved")
            for i in range(0, 48, 3):
                peer = split / "twins" / str(i)
                peer.unlink()
                peer.write_bytes(b"new inode")
        if step <= 3:
            offset, word = self.words[step - 1]
            for i, region in enumerate(self.stress.split):
                region[offset : offset + 4] = word
                if i % 4 >= 2:
                    region.flush()
        if step == 4:
            self.stress.resources.close()

    def validate(self, step, old, new):
        for m in self.ns["mappings"]:
            m.close()
        for p in self.ns["changed"]:
            name = p.relative_to(self.src)
            assert (old / name).read_bytes() != (new / name).read_bytes(), name
        assert (new / "initially-excluded/child").read_bytes() == b"recover"
        silent = 0
        for i in range(48):
            name = Path("split") / ("mappings" if step < 2 else "moved") / str(i)
            p = new / name
            data = p.read_bytes()
            assert len(data) == 49152
            for index, (off, word) in enumerate(self.words):
                assert data[off : off + 4] == (word if step > index else b"AAAA")
            assert p.samefile(new / "split/twins" / str(i)) == (step < 2 or i % 3 != 0)
            before = old / ("split/mappings/" + str(i) if step == 2 else name)
            if step <= 3:
                assert before.read_bytes() != data
                a, b = before.stat(), p.stat()
                silent += all(getattr(a, k) == getattr(b, k) for k in ("st_size", "st_ino", "st_mtime_ns", "st_ctime_ns"))
        if step <= 2:
            for i in range(16):
                for prefix in ("north", "south", "outgoing"):
                    key = f"{prefix}-{i:02}/nest/name"
                    assert (old / key).read_bytes() != (new / key).read_bytes()
            for i in range(24):
                assert (old / "red" / str(i)).read_bytes() != (new / "red" / str(i)).read_bytes()
            for i in range(12):
                for key in (f"right/{i}" if i != 1 else "link-out", f"third/{i}/..namedfork/rsrc"):
                    assert (old / "pressure-1" / key).read_bytes() != (new / "pressure-1" / key).read_bytes()
                left, right = ("left", "swapped") if step == 1 else ("swapped", "left")
                assert (old / "pressure-1" / left / str(i)).read_bytes() != (new / "pressure-1" / right / str(i)).read_bytes()
        return dict(rolling_mappings=len(self.ns["changed"]), silent_split_files=silent, swapped_directories=16 if step <= 2 else 0)

    def close(self):
        for m in self.ns.get("mappings", []):
            m.close()
        if "db" in self.ns:
            self.ns["db"].close()
        self.stress.resources.close()
