"""Policy changes within a fixed selection, plus edits via the alternate Data spelling."""

import os
from pathlib import Path

from cases import _call, _fork, _mapping
from workers import guard

TAG = b"Signature: 8a477f597d28d172789f06886806bc55"
TM = b"com.apple.metadata:com_apple_backup_excludeItem"
OPTIONS = ["--exclude", "never", "--exclude", ".marker", "--exclude-caches", "--exclude-if-present", ".marker:SKIP", "--exclude-larger-than", "64k"]


def tag(path, enabled):
    if enabled:
        _call("setxattr", os.fsencode(path), TM, b"excluded", 8, 0, 0)
    else:
        _call("removexattr", os.fsencode(path), TM, 0)


class Policy:
    steps = 3

    def __init__(self, src):
        guard()
        self.root = src
        self.other = Path("/System/Volumes/Data") / src.relative_to("/")
        self.mapping = None

    def seed(self):
        r = self.root
        r.mkdir()
        assert self.other.samefile(r)
        for name in ("tag", "hidden", "size", "tm", "other", "linked", "moving", "dirty"):
            (r / name).mkdir()
            (r / name / "keep").write_bytes(b"kept")
        (r / "hidden/.marker").write_bytes(b"KEEP")
        (r / "size/.marker").write_bytes(b"K")
        os.link(r / "hidden/.marker", self.other.parent / "outside")
        (r / "size/file").write_bytes(b"X" * 70000)
        for key in ("tag", "moving"):
            (r / key / "CACHEDIR.TAG").write_bytes(TAG)
        tag(r / "tm", True)
        tag(r / "other/keep", True)
        os.link(r / "linked/keep", self.other / "never")
        p = r / "dirty/mapped"
        p.write_bytes(b"M" * 8192)
        _fork(p).write_bytes(b"A" * 8192)
        self.mapping = _mapping(p)

    def change(self, step):
        r = self.other
        if step == 1:
            (r.parent / "outside").write_bytes(b"SKIP")
            (r / "tag/CACHEDIR.TAG").write_bytes(b"Q" * len(TAG))
            (r / "size/file").write_bytes(b"small")
            tag(r / "tm", False)
            tag(r / "other/keep", False)
            (r / "moving/CACHEDIR.TAG").unlink()
            (r / "moving").rename(r / "moved")
            self.mapping[1024:1028] = b"MMAP"
            self.mapping.flush()
        elif step == 2:
            self.mapping.close()
            (r / "never").write_bytes(b"after!")
            (r / "hidden/.marker").unlink()
            (r / "tag/CACHEDIR.TAG").write_bytes(TAG)
            (r / "size/file").write_bytes(b"Y" * 70000)
            tag(r / "tm", True)
            tag(r / "other/keep", True)
            _fork(r / "dirty/mapped").write_bytes(b"B" * 8192)
        else:
            assert step == 3

    def validate(self, step, old, new):
        assert (new / "dirty/mapped").read_bytes()[1024:1028] == b"MMAP"
        assert (new / "linked/keep").read_bytes() == (b"kept" if step == 1 else b"after!")
        assert _fork(new / "dirty/mapped").read_bytes() == (b"A" if step == 1 else b"B") * 8192
        assert (new / "moved/keep").read_bytes() == b"kept"
        return dict(quiet=step == 3, excluded_alias_write=step == 2)

    def close(self):
        if self.mapping is not None:
            self.mapping.close()


def selected(root, path):
    # This is the independent frozen fixture oracle. Do not consult restic's filters or saved index.
    name = str(path.relative_to(root))
    if name in {"never", "size/.marker", "hidden/.marker"}:
        return False
    if name == "size/file":
        return path.stat().st_size <= 65536
    if name == "hidden/keep":
        marker = root / "hidden/.marker"
        return not marker.exists() or not marker.read_bytes().startswith(b"SKIP")
    if name == "tag/keep":
        return not (root / "tag/CACHEDIR.TAG").read_bytes().startswith(TAG)
    if name in ("tm", "other/keep"):
        from verify import _xattrs

        return TM not in _xattrs(path)
    return True
