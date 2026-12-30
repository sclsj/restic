"""Only for the isolated, synthetic GitHub-hosted source created by run.sh."""
import fcntl
import json
import os
from pathlib import Path
import plistlib
import re
import shutil
import stat
import subprocess
import sys
import time

work, case = Path(sys.argv[1]), sys.argv[2]
volume = Path("/Volumes/DeltaLabSource")
assert __debug__ and os.environ["GITHUB_ACTIONS"] == "true" and os.geteuid() == 0
assert work.parent == Path("/private/tmp") and work.name.startswith("idx-cli.")
info = plistlib.loads(subprocess.check_output(["diskutil", "info", "-plist", volume]))
assert volume.is_mount() and info["VolumeUUID"] == os.environ["HOSTED_VOLUME"]
assert info["MountPoint"] == str(volume) and volume.stat().st_dev != work.stat().st_dev
os.chdir(work)
src = volume/"src"
src.mkdir()
(work/"cache").mkdir()
(work/"frozen").mkdir()
TM = "com.apple.metadata:com_apple_backup_excludeItem"
FORK = "com.apple.ResourceFork"
tag = b"Signature: 8a477f597d28d172789f06886806bc55"
policy = work/"policy"
policy.write_text("never\n.marker\n")
args = ["backup", "--use-fs-snapshot", "--one-file-system", "--resume=false",
        "--no-scan", "--storage-profile", "none", "--apfs-snapshot-volume", str(volume),
        "--apfs-clone-dedupe=false", "--exclude-file", str(policy), "--exclude-caches",
        "--exclude-if-present", ".marker:SKIP", "--exclude-larger-than", "64k"]
counter = 0

def run(*argv, repo="repo", env=None, code=0, silent=False):
    cmd = [work/("instrumented" if env else "restic"), "--cache-dir", work/"cache", "-r", work/repo, *argv]
    proc = subprocess.run(cmd, env=dict(os.environ, **(env or {})), stdout=subprocess.PIPE,
                          stderr=subprocess.STDOUT, text=True)
    if not silent or proc.returncode != code:
        print(proc.stdout[-3000:], flush=True)
    assert proc.returncode == code, (argv, proc.returncode, code)
    return proc.stdout

def state():
    paths = list((work/"cache").glob("restic-indexed-*"))
    assert len(paths) == 1, paths
    return paths[0]

def backup(mode, env=None, code=0):
    if not env or "LAB_USE_SNAPSHOT" not in env:
        time.sleep(2)
    start = time.monotonic()
    out = run(*args, "--apfs-indexed-replication", src, env=env, code=code)
    print("ELAPSED", case, mode, time.monotonic()-start)
    if code:
        return
    assert "indexed mode="+mode+" " in out, out
    assert ("indexed fallback:" in out) == (mode == "rebuild")
    assert not (state()/"work.db").exists() and not (state()/"pending.enc").exists()
    head = re.search(r"indexed committed parent=(\w+) tree=(\w+) source=(\S+) uuid=(\S+)", out)
    assert head, out
    return head.groups(), out

def attrs(p):
    st = p.lstat()
    x = {k:os.getxattr(p,k,follow_symlinks=False) for k in os.listxattr(p, follow_symlinks=False)}
    birth = getattr(st,"st_birthtime_ns",round(st.st_birthtime*1e9))
    return st.st_mode, st.st_uid, st.st_gid, st.st_flags, st.st_mtime_ns, birth, x

def acl(p):
    return subprocess.check_output(["/bin/ls","-lde",p],text=True).splitlines()[1:]

def compare(frozen, restored):
    expected = {Path(".")}
    links, back = {}, {}
    negatives = policy.read_text().splitlines()
    for p in sorted(frozen.rglob("*")):
        rel = p.relative_to(frozen)
        if rel.parent not in expected or p.name in negatives or TM in os.listxattr(p,follow_symlinks=False):
            continue
        if p.is_file() and p.stat().st_size > 65536:
            continue
        if any(p.name != name and (p.parent/name).exists() and (p.parent/name).read_bytes().startswith(prefix)
               for name,prefix in [(".marker",b"SKIP"),("CACHEDIR.TAG",tag)]):
            continue
        expected.add(rel)
    actual = {p.relative_to(restored) for p in restored.rglob("*")} | {Path(".")}
    assert expected == actual, (expected-actual, actual-expected)
    for rel in sorted(expected):
        a,b = frozen/rel,restored/rel
        x,y = attrs(a),attrs(b)
        assert x == y, (rel,x[:6],y[:6],x[-1].keys(),y[-1].keys())
        if a.name == "acl":
            assert acl(a) == acl(b), rel
        if a.is_symlink():
            assert os.readlink(a) == os.readlink(b), rel
        elif a.is_file():
            assert a.read_bytes() == b.read_bytes(), rel
            i,j = a.stat().st_ino,b.stat().st_ino
            assert links.setdefault(i,j) == j and back.setdefault(j,i) == i, rel
    return len(expected)

def verify(result):
    global counter
    (ident, tree, name, uuid), _ = result
    counter += 1
    pin = dict(LAB_USE_SNAPSHOT=name, LAB_USE_UUID=uuid)
    run(*args, "--force", src, repo="forced", env=pin)
    # Compare actual publications, not the plan or the in-memory result.
    for repo, snap in [("repo",ident),("forced","latest")]:
        obj = json.loads(run("cat","snapshot",snap,repo=repo,silent=True))
        assert obj["tree"] == tree, (repo,tree,obj["tree"])
    frozen = work/"frozen"
    subprocess.run(["/sbin/mount_apfs","-s",name,"-o","ro,nobrowse",volume,frozen],check=True)
    try:
        assert os.statvfs(frozen).f_flag & os.ST_RDONLY
        for repo, snap in [("repo",ident),("forced","latest")]:
            out = work/f"restore-{repo}-{counter}"
            run("restore",snap,"--target",out,"--verify",repo=repo,silent=True)
            count = compare(frozen/"src",out/str(src)[1:])
            print("VERIFIED",case,counter,repo,"entries",count,"tree",tree,"uuid",uuid)
    finally:
        subprocess.run(["/sbin/umount",frozen],check=True)

(src/"stable").mkdir()
(src/"stable/keep").write_bytes(b"stable")
(src/"acl").write_bytes(b"initial")
subprocess.run(["chmod","+a","everyone allow read",src/"acl"],check=True)
os.setxattr(src/"acl","org.restic.test",b"attribute")
(src/"alias").hardlink_to(src/"acl")
(src/"never").write_bytes(b"omitted")
(src/"switch").write_bytes(b"policy")
(src/"flags").write_bytes(b"visible")
os.chflags(src/"flags",stat.UF_HIDDEN)
if case == "policy":
    for directory in ["tag","hidden","size","tm","other"]:
        (src/directory).mkdir()
        (src/directory/"keep").write_bytes(b"kept")
    (src/"hidden/.marker").write_bytes(b"KEEP")
    (volume/"outside").hardlink_to(src/"hidden/.marker")
    (src/"tag/CACHEDIR.TAG").write_bytes(tag)
    (src/"size/file").write_bytes(b"X"*70000)
    os.setxattr(src/"tm",TM,b"excluded")
elif case == "forks":
    for i in range(128):
        d = src/f"d{i:03}"
        d.mkdir()
        for n in range(8):
            (d/f"f{n}").write_bytes(b"constant")
        os.setxattr(d/"f0",FORK,bytes([i+1])*8192)
run("init")
shutil.copytree("repo","forced")
verify(backup("seed"))
if case == "policy":
    (volume/"outside").write_bytes(b"SKIP")
    (src/"tag/CACHEDIR.TAG").write_bytes(b"Q"*len(tag))
    (src/"size/file").write_bytes(b"small")
    os.removexattr(src/"tm",TM)
    os.setxattr(src/"other/keep",TM,b"excluded")
    verify(backup("selective"))
    (src/"hidden/.marker").unlink()
    (src/"tag/CACHEDIR.TAG").write_bytes(tag)
    (src/"size/file").write_bytes(b"Y"*70000)
    os.setxattr(src/"tm",TM,b"excluded")
    os.removexattr(src/"other/keep",TM)
    verify(backup("selective"))
    policy.write_text("never\n.marker\nswitch\n")
    verify(backup("rebuild"))
elif case == "recovery":
    fd = os.open(state(),os.O_RDONLY)
    fcntl.flock(fd,fcntl.LOCK_EX)
    try:
        rejected = subprocess.run([work/"restic","--cache-dir",work/"cache","-r",work/"repo",*args,
                                   "--apfs-indexed-replication",src],capture_output=True,text=True)
        assert rejected.returncode != 0 and "lock indexed state" in rejected.stderr, rejected
        print("LOCK rejected")
    finally:
        os.close(fd)
    (src/"acl").write_bytes(b"changed through alias")
    backup("before",dict(LAB_EXIT="before"),73)
    run("unlock")
    assert len(json.loads(run("snapshots","--json",silent=True))) == 1
    verify(backup("selective"))
    (src/"alias").write_bytes(b"published before head")
    backup("between",dict(LAB_EXIT="between"),74)
    run("unlock")
    assert len(json.loads(run("snapshots","--json",silent=True))) == 3
    (src/"acl").write_bytes(b"newer than interrupted")
    verify(backup("rebuild"))
    with (state()/"index.enc").open("ab") as f:
        f.write(b"trailer")
    verify(backup("rebuild"))
elif case == "forks":
    verify(backup("selective"))
    os.setxattr(src/"d003/f0",FORK,b"Z"*8192)
    os.removexattr(src/"d004/f0",FORK)
    (src/"d005/f0").write_bytes(b"changed data, same fork")
    (src/"d006").rename(src/"moved")
    verify(backup("selective"))
else:
    raise ValueError(case)
run("check","--read-data")
print("COMPLETE",case,counter,"pairs")
