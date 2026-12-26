"""Compare no-follow Darwin metadata independently of restic's Go structs."""
import ctypes as c
import errno
import os
from pathlib import Path
import struct
import subprocess
import sys

lib = c.CDLL(None, use_errno=True)
lib.acl_get_link_np.restype = c.c_void_p
lib.acl_to_text.restype = c.c_void_p
lib.acl_to_text.argtypes = [c.c_void_p, c.c_void_p]
lib.acl_free.argtypes = [c.c_void_p]
# attrlist for ATTR_CMN_CRTIME. Darwin packs the returned timespec immediately after a 32-bit length.
birth_attrs = struct.pack("=HHIIIII", 5, 0, 0x200, 0, 0, 0, 0)
no_follow = 1


def birth_ns(path):
    buf = c.create_string_buffer(20)
    if lib.getattrlist(os.fsencode(path), birth_attrs, buf, len(buf), no_follow):
        raise OSError(c.get_errno(), "getattrlist", path)
    length, sec, nsec = struct.unpack("=Iqq", buf.raw)
    assert length == 20 and 0 <= nsec < 10**9
    return sec * 10**9 + nsec


def acl(path):
    ptr = lib.acl_get_link_np(os.fsencode(path), 0x100)  # ACL_TYPE_EXTENDED
    if not ptr:
        if c.get_errno() == errno.ENOENT:
            return None
        raise OSError(c.get_errno(), "acl_get_link_np", path)
    try:
        text = lib.acl_to_text(ptr, None)
        if not text:
            raise OSError(c.get_errno(), "acl_to_text", path)
        try:
            return c.string_at(text)
        finally:
            lib.acl_free(text)
    finally:
        lib.acl_free(ptr)


def metadata(path):
    st = path.lstat()
    return dict(acl=acl(path), flags=st.st_flags, birth_ns=birth_ns(path), mtime_ns=st.st_mtime_ns)


def seed_times(path):
    # Non-microsecond values expose lossy conversions through floating-point seconds or timeval.
    birth = 1600000000123456789
    mtime = 1610000000987654321
    attrs = struct.pack("=HHIIIII", 5, 0, 0x200 | 0x400, 0, 0, 0, 0)  # ATTR_CMN_CRTIME | ATTR_CMN_MODTIME
    value = struct.pack("=qqqq", *divmod(birth, 10**9), *divmod(mtime, 10**9))
    if lib.setattrlist(os.fsencode(path), attrs, value, len(value), no_follow):
        raise OSError(c.get_errno(), "setattrlist", path)
    assert (birth_ns(path), path.lstat().st_mtime_ns) == (birth, mtime), metadata(path)


def compare(source, target):
    count = 0
    for path in [source, *source.rglob("*")]:
        expected = metadata(path)
        actual = metadata(target / path.relative_to(source))
        assert expected == actual, (path, expected, actual)
        count += 1
    print("DARWIN_METADATA_OK", count, "entries including root, ACLs, flags, birth_ns and mtime_ns", flush=True)


if __name__ == "__main__":
    if not __debug__:
        sys.exit("assertions must be enabled")
    if sys.argv[1] == "--seed":
        for name in sys.argv[2:]:
            seed_times(Path(name))
    else:
        if len(sys.argv) == 4:
            # Run the pinned mutation verifier's content, link, SQLite, ownership, xattr and forced-control checks too.
            subprocess.run([sys.executable, os.environ["MUTATION_VERIFIER"], *sys.argv[1:]], check=True)
        compare(Path(sys.argv[1]), Path(sys.argv[2]))
