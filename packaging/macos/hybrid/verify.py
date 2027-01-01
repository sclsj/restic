"""Independent checks on disposable Mac fixtures, run only after publication."""

import ctypes as c
import errno
import hashlib
import os
from pathlib import Path
import runpy
import shutil
import sqlite3
import stat
import tempfile

_darwin = runpy.run_path(str(Path(__file__).resolve().parents[1] / "check-darwin-metadata.py"))
_lib = c.CDLL(None, use_errno=True)
_lib.listxattr.argtypes = [c.c_char_p, c.c_void_p, c.c_size_t, c.c_int]
_lib.getxattr.argtypes = [c.c_char_p, c.c_char_p, c.c_void_p, c.c_size_t, c.c_uint32, c.c_int]
_lib.listxattr.restype = _lib.getxattr.restype = c.c_ssize_t
_NOFOLLOW = 1  # Darwin XATTR_NOFOLLOW
_BLOCK = 1024 * 1024


def _xattrs(path):
    def read(fn, *args):
        def call(buf, size):
            result = fn(os.fsencode(path), *args, buf, size, *([0] if args else []), _NOFOLLOW)
            if result < 0:
                raise OSError(c.get_errno(), fn.__name__, path)
            return result

        size = call(None, 0)
        buf = c.create_string_buffer(max(1, size))
        if call(buf, size) != size:
            raise ValueError(f"xattr changed while verifying {path}")
        return buf.raw[:size]

    return {name: read(_lib.getxattr, name)
            for name in read(_lib.listxattr).split(b"\0") if name}


def _next_data(file, offset, size):
    try:
        return os.lseek(file.fileno(), offset, os.SEEK_DATA)
    except OSError as exc:
        if exc.errno == errno.ENXIO:  # hole through EOF
            return size
        if exc.errno in (errno.EINVAL, errno.ENOTSUP):
            return offset
        raise


def _equal_bytes(a, b, sa, sb):
    if sa.st_size != sb.st_size:
        return False
    size = sa.st_size
    sparse = size > _BLOCK and max(sa.st_blocks, sb.st_blocks) * 512 < size
    with a.open("rb", buffering=0) as left, b.open("rb", buffering=0) as right:
        offset = 0
        while offset < size:
            # A hole may be materialized as zeros on restore. Skip only ranges
            # both files report as holes, using positional I/O after lseek.
            if sparse:
                offset = min(_next_data(left, offset, size), _next_data(right, offset, size))
                if offset == size:
                    break
            length = min(_BLOCK, size - offset)
            chunk = os.pread(left.fileno(), length, offset)
            if len(chunk) != length:
                raise OSError(f"short read at {offset} in {a}")
            if chunk != os.pread(right.fileno(), length, offset):
                return False
            offset += length
    return True


def _roots(a, b):
    a, b = Path(a), Path(b)
    for path in (a, b):
        if not path.is_absolute() or not stat.S_ISDIR(path.lstat().st_mode):
            raise ValueError(f"expected absolute fixture directory, got {path}")
    if a.samefile(b):
        raise ValueError("verification requires two different directories")
    return a, b


def verify(source, restored, selected=None):
    """Check the complete selected src tree and return its size including root."""
    source, restored = _roots(source, restored)
    links, reverse = {}, {}

    def compare(a, b):
        sa, sb = a.lstat(), b.lstat()
        rel = a.relative_to(source)
        for field in ("st_mode", "st_uid", "st_gid"):
            if getattr(sa, field) != getattr(sb, field):
                raise AssertionError((rel, field, getattr(sa, field), getattr(sb, field)))
        expected, actual = _darwin["metadata"](a), _darwin["metadata"](b)
        if expected != actual:
            raise AssertionError((rel, [k for k in expected if expected[k] != actual[k]]))
        if _xattrs(a) != _xattrs(b):
            raise AssertionError((rel, "xattrs including resource fork"))
        if stat.S_ISDIR(sa.st_mode):
            names, got = set(os.listdir(a)), set(os.listdir(b))
            if selected is not None:
                names = {name for name in names if selected(source, a / name)}
            if names != got:
                raise AssertionError((rel, "missing", sorted(names - got)[:8],
                                      "extra", sorted(got - names)[:8]))
            return 1 + sum(compare(a / name, b / name) for name in sorted(names))
        if stat.S_ISLNK(sa.st_mode):
            if os.readlink(a) != os.readlink(b):
                raise AssertionError((rel, "symlink target"))
        elif stat.S_ISREG(sa.st_mode):
            # Only links within the selection must be recreated. A source
            # inode can also have aliases outside the synthetic backup tree.
            i, j = (sa.st_dev, sa.st_ino), (sb.st_dev, sb.st_ino)
            if sa.st_nlink > 1 or sb.st_nlink > 1:
                if links.setdefault(i, j) != j or reverse.setdefault(j, i) != i:
                    raise AssertionError((rel, "hard-link topology"))
            if not _equal_bytes(a, b, sa, sb):
                raise AssertionError((rel, "file contents or size"))
        elif not stat.S_ISFIFO(sa.st_mode):
            raise AssertionError((rel, "unsupported fixture node", sa.st_mode))
        return 1

    return compare(source, restored)


def _witnesses():
    # Historical Time Machine names pinned by replication/verify.py.
    def mapped(kinds):
        return {f"map-{age}-{fd}-{kind}-{off}/data"
                for age in ("fresh", "hot") for fd in ("detached", "fd")
                for kind in kinds for off in (0, 32769)}

    silent = mapped(("active", "reader", "readonly")) | {"control-gap/data", "sqlite/db-shm"}
    names = silent | mapped(("async", "sync", "unmap")) | {
        "name-atomic/data", "name-swap/data", "name-swap/peer", "random-195/data",
        "random-224/data", "sqlite/db-wal",
    }
    names.update(f"flush-{n}-held/data" for n in ("append", "pwrite", "write", "writev"))
    names.update(f"restored-mtime-{n}/data" for n in ("dup", "pwrite", "stdio", "sync", "write", "writev"))
    names.update(f"sparse-punch-{n}/data" for n in ("0-4096", "0-65536", "16384-16384", "32768-32768", "4096-4096"))
    digest = hashlib.sha256("\n".join(sorted(names)).encode()).hexdigest()
    if len(names) != 71 or len(silent) != 26 or digest != "be27169a3b362849445a86a49d329afa47f3d117a85d45b43b3e574002753997":
        raise AssertionError("historical witness list changed")
    return names, silent


def check_witnesses(old, new):
    """Check mutation-fuzz-9127's frozen A→B transition, independently of the planner."""
    old, new = _roots(old, new)
    names, silent = _witnesses()
    for name in sorted(names):
        a, b = old / name, new / name
        sa, sb = a.lstat(), b.lstat()
        if not stat.S_ISREG(sa.st_mode) or not stat.S_ISREG(sb.st_mode) or _equal_bytes(a, b, sa, sb):
            raise AssertionError((name, "missing byte mutation"))
        # ctime matters to change detection between frozen sources only.
        if name in silent:
            for field in ("st_ino", "st_size", "st_mtime_ns", "st_ctime_ns"):
                if getattr(sa, field) != getattr(sb, field):
                    raise AssertionError((name, "expected silent mutation", field))
    # Never open a snapshot's SQLite DB in place. Let SQLite rebuild SHM
    # from the committed WAL in a private copy, independent of SHM bytes.
    with tempfile.TemporaryDirectory() as tmp:
        for name in ("db", "db-wal"):
            shutil.copyfile(new / "sqlite" / name, Path(tmp) / name)
        db = sqlite3.connect(Path(tmp) / "db")
        try:
            if db.execute("pragma integrity_check").fetchall() != [("ok",)] or \
                    db.execute("select k from t").fetchall() != [(71,)]:
                raise AssertionError("missing or damaged committed SQLite transaction")
        finally:
            db.close()
    return len(names), len(silent)
