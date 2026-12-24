"""Read-only shadow plan. Never sends a skip list to the archiver."""
from collections import Counter, defaultdict
import ctypes as c
import hashlib
import json
import os
from pathlib import Path
import resource
import stat
import subprocess
import sys
import time

if not (__debug__ and sys.platform == "darwin" and os.getenv("GITHUB_ACTIONS") == "true"
        and os.getenv("RESTIC_EPHEMERAL_MAC") == "1" and os.getuid() == 0
        and os.uname().machine == "arm64"
        and subprocess.check_output(["sw_vers", "-buildVersion"]).strip() in (b"24H241", b"25G342")):
    sys.exit("Pinned hosted machines only")

lib = c.CDLL(None, use_errno=True)
mounts = list(map(Path, sys.argv[1:3]))
src = Path(sys.argv[3]).relative_to("/")
assert Path("/") / src == Path.cwd() / "src" and Path.cwd().parent == Path("/private/tmp")
assert mounts[0].stat().st_dev != mounts[1].stat().st_dev
assert all(os.statvfs(m).f_flag & os.ST_RDONLY for m in mounts)
rows = json.load(sys.stdin)
assert len(rows) < 100000  # tiny tests only
ids = dict(rows)
assert len(ids) == len(rows)


def fsid(m):
    # Darwin arm64 statfs64. Verify the device before trusting the structure.
    buf = c.create_string_buffer(4096)
    assert lib.statfs(os.fsencode(m), buf) == 0
    result = c.create_string_buffer(buf.raw[48:56], 8)
    assert int.from_bytes(result.raw[:4], "little") == m.stat().st_dev & 0xffffffff
    return result


def lookup(fid, oid, opts=None):
    buf = c.create_string_buffer(4096)
    args = (buf, len(buf), fid, c.c_uint64(oid))
    rc = lib.fsgetpath(*args) if opts is None else lib.fsgetpath_ext(*args, opts)
    if rc <= 0:
        raise OSError(c.get_errno(), "lookup")
    return Path(os.fsdecode(buf.value))


def checked_path(m, fid, key, inode):
    p = lookup(fid, key)
    if not p.is_relative_to(m) or ".." in p.parts or p.parent.resolve() != p.parent:
        raise ValueError("containment")
    s = p.lstat()
    if s.st_ino != inode or s.st_dev != m.stat().st_dev:
        raise ValueError("identity")
    return p, s


def aliases(m, fid, inode):
    p, st = checked_path(m, fid, inode, inode)
    if stat.S_ISDIR(st.st_mode) or st.st_nlink == 1:
        return {p}, st
    if not stat.S_ISREG(st.st_mode) or not 1 < st.st_nlink <= 512:
        raise ValueError("unsupported-links")
    value = c.c_uint64(inode)
    seen, names = set(), set()
    for _ in range(st.st_nlink + 1):
        if lib.fsctl(os.fsencode(m), c.c_ulong(0xc0084a0a), c.byref(value), 0):
            raise OSError(c.get_errno(), "next-link")
        if value.value == 0:
            if len(names) != st.st_nlink or p not in names:
                raise ValueError("incomplete")
            return names, st
        q, s = checked_path(m, fid, value.value, inode)
        if value.value in seen or q in names or s.st_nlink != st.st_nlink:
            raise ValueError("duplicate")
        seen.add(value.value)
        names.add(q)
    raise ValueError("unterminated")


def selected(rel):
    return not rel.parts or rel.parts[0] != "lab-exclude"


def plan(m, side, under=src):
    start = time.monotonic()
    fid = fsid(m)
    root = m / under
    dirty, descend, mapped = {Path(".")}, set(), {}
    errors = Counter()
    for oid, kind in rows:
        if kind == (1 if side == 0 else 3):
            continue
        try:
            names, st = aliases(m, fid, oid)
            rels = {p.relative_to(root) for p in names if p.is_relative_to(root)}
            if not rels:
                continue
            mapped[oid] = rels
            for rel in filter(selected, rels):
                dirty.update(rel.parents)
                # Reevaluate descendant rules on changed or moved directories.
                if stat.S_ISDIR(st.st_mode):
                    descend.add(rel)
        except (OSError, ValueError, RuntimeError) as e:
            errors[str(e) if isinstance(e, ValueError) else getattr(e, "errno", -1)] += 1
    resolved = time.monotonic()
    reached, visited = set(), set()
    stack = [(Path("."), False)]
    while stack:
        d, deep = stack.pop()
        deep |= d in descend
        visited.add(d)
        for p in (root / d).iterdir():
            rel = p.relative_to(root)
            if not selected(rel):
                continue
            s = p.lstat()
            reached.add(rel)
            if stat.S_ISDIR(s.st_mode) and (deep or rel in dirty or rel in descend):
                stack.append((rel, deep))
    end = time.monotonic()
    print("PLAN" if under == src else "QUIET_PLAN", side, "rows", len(rows), "mapped", len(mapped), "failures", dict(errors),
          "resolve_ms", round(1000*(resolved-start), 3), "scan_ms", round(1000*(end-resolved), 3),
          "dirs", len(visited), "reached", len(reached), "rss", resource.getrusage(0).ru_maxrss,
          "fallback=forced", flush=True)
    return reached, mapped


plans = [plan(m, i) for i, m in enumerate(mounts)]

# Project the same native pages onto a root where only one nested file's
# bytes changed. No result here ever enables skipping in the archiver.
steady = src/"steady"
key = Path("branch/leaf/data")
controls = [plan(m, i, steady) for i, m in enumerate(mounts)]
pairs = [m/steady/key for m in mounts]
for rel in (Path("."), Path("branch"), Path("branch/leaf"), key):
    stats = [(m/steady/rel).lstat() for m in mounts]
    print("QUIET_PATH", str(rel), "native", [ids.get(x.st_ino) for x in stats],
          "same_stat", len({(x.st_ino,x.st_size,x.st_mtime_ns,x.st_ctime_ns) for x in stats}) == 1,
          "reached", [rel in plan_result[0] for plan_result in controls])
changed_bytes = pairs[0].read_bytes() != pairs[1].read_bytes()
print("QUIET_CONTENT", changed_bytes, "unreached", [key not in p[0] for p in controls], flush=True)
assert changed_bytes, "no frozen quiet witness"


def oracle(m, side):
    root = m / src
    reached, mapped = plans[side]
    result, links = {}, defaultdict(set)
    dirs = 0
    for p in root.rglob("*"):
        s = p.lstat()
        rel = p.relative_to(root)
        links[s.st_ino].add(rel)
        if not selected(rel):
            continue
        if stat.S_ISDIR(s.st_mode):
            dirs += 1
        value = (hashlib.sha256(p.read_bytes()).digest() if stat.S_ISREG(s.st_mode)
                 else os.readlink(p) if stat.S_ISLNK(s.st_mode) else None)
        result[rel] = (s.st_ino, s.st_mode, s.st_nlink, s.st_mtime_ns, value)
    bad = sum(mapped.get(i) != names for i, names in links.items() if i in ids)
    print("ORACLE", side, "dirs_below_root", dirs, "in_scope_id_mismatches", bad,
          "nonvisited", len(result.keys()-reached))
    fid = fsid(m)
    for name in ("hardlink-write-base/data", "name-move-dir/peer", "name-delete/data", "name-recreate/data"):
        p = root / name
        if not p.exists():
            continue
        oid = p.stat().st_ino
        try:
            paths, _ = aliases(m, fid, oid)
            print("ALIAS", side, name, "total", len(paths), "inside", len(links[oid]),
                  "selected", sum(map(selected, links[oid])), "exact", paths == {root / q for q in links[oid]} |
                  ({root.parent/"outside/outside-link"} if name.startswith("hardlink") else set()))
        except (ValueError, OSError) as e:
            print("ALIAS_FAILED", side, name, repr(e))
    p = root / "hardlink-write-base/data"
    oid = c.c_uint64(p.stat().st_ino)
    if hasattr(lib, "openbyid_np"):
        fd = lib.openbyid_np(fid, c.byref(oid), os.O_RDONLY | os.O_NOFOLLOW)
        if fd >= 0:
            print("OPENBYID", side, os.path.samestat(os.fstat(fd), p.stat()))
            os.close(fd)
        else:
            print("OPENBYID_ERR", side, c.get_errno())
    denied = root.parent / "outside/denied"
    inode = denied.stat().st_ino
    pid = os.fork()
    if not pid:
        os.setgroups([])
        os.setgid(65534)
        os.setuid(65534)
        try:
            lookup(fid, inode).lstat()
            print("UNEXPECTED_ACCESS", flush=True)
        except OSError as e:
            print("DENIED", side, e.errno, flush=True)
        os._exit(0)
    assert os.waitpid(pid, 0)[1] == 0
    return result


a, b = [oracle(m, i) for i, m in enumerate(mounts)]
changed = {p for p in a.keys() | b.keys() if a.get(p) != b.get(p)}
missed = {p for p in changed if any(p in rec and p not in plans[i][0] for i, rec in enumerate((a, b)))}
silent = {p for p in a.keys() & b.keys() if a[p][-1] != b[p][-1] and b[p][0] not in ids}
print("COVERAGE", len(changed), "unreached", len(missed), "content_without_id", len(silent),
      "recreated_same_inode", a[Path("name-recreate/data")][0] == b[Path("name-recreate/data")][0])
out = Path(os.environ["RUNNER_TEMP"]) / "native-results"
(out / "coverage.json").write_text(json.dumps({k:sorted(map(str,v)) for k,v in
    dict(unreached=missed, content_without_id=silent).items()}, indent=2))
for name in ("sqlite/db-wal", "sqlite/db-shm", "control-gap/data", "sparse-punch-0-4096/data",
             "name-delete/data", "name-move-dir/peer", "name-move-dir-new/peer"):
    p = Path(name)
    print("WITNESS", name, "changed", p in changed, "id", [ids.get(rec[p][0]) if p in rec else "-" for rec in (a,b)],
          "reached", [p in plan[0] for plan in plans])
# Contrast a synthetic live /private/tmp path with its Data spelling, outside measured work.
live = Path("/System/Volumes/Data")
for opt in (None, 0x80, 0x200, 0x280):
    try:
        p = lookup(fsid(live), (Path.cwd()/"outside/denied").stat().st_ino, opt)
        print("FIRMLINK", opt, "physical", p.is_relative_to(live), "identity",
              p.samefile(Path.cwd()/"outside/denied"))
    except (OSError, AttributeError) as e:
        print("FIRMLINK_ERROR", opt, repr(e))
