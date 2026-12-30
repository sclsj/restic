"""Only for the isolated, synthetic GitHub-hosted source created by run.sh."""
import ctypes
import fcntl
import hashlib
import json
import os
from pathlib import Path
import plistlib
import re
import runpy
import shutil
import stat
import subprocess
import sys
import time

work, case = Path(sys.argv[1]), sys.argv[2]
transition = case == "data-transition"
root_case = case == "data-root" or transition
data = case in ("data-users","data-private") or root_case
volume = Path("/System/Volumes/Data" if data else "/Volumes/DeltaLabSource")
assert __debug__ and os.environ["GITHUB_ACTIONS"] == "true" and os.geteuid() == 0
assert work.parent == Path("/private/tmp") and work.name.startswith("idx-cli.")
info = plistlib.loads(subprocess.check_output(["diskutil", "info", "-plist", volume]))
assert info["VolumeUUID"] == os.environ["HOSTED_VOLUME"]
if data:
    # A volume group can share st_dev with its parent. Require the actual
    # mounted device, filesystem type and exact Data mount instead.
    inventory = subprocess.check_output(["/sbin/mount"],text=True).splitlines()
    hits = [row for row in inventory if row.startswith(info["DeviceNode"]+" on "+str(volume)+" (apfs,")]
    print("MOUNT",case,"diskutil",info.get("MountPoint"),"matches",len(hits),
          "is_mount",volume.is_mount(),"devices",[p.stat().st_dev for p in (volume,volume.parent,work)],
          "root_inode",volume.stat().st_ino)
    assert len(hits) == 1 and not volume.is_symlink()
else:
    assert volume.is_mount()
assert info["MountPoint"] == str(volume) and (volume.stat().st_dev == work.stat().st_dev) == data
darwin = runpy.run_path(str(Path(__file__).resolve().parents[2]/"check-darwin-metadata.py"))
os.chdir(work)
src = target = volume/"src"
cache = work/"cache"
relative = Path("src")
if data:
    import tempfile
    parent = "/private/tmp" if case == "data-private" else "/Users/Shared"
    alias = Path(tempfile.mkdtemp(prefix="ResticLab",dir=parent))
    relative = alias.relative_to("/")
    physical = volume/relative
    assert os.path.samefile(physical,alias) and os.stat(alias).st_dev == volume.stat().st_dev
    src = physical if root_case else alias
    target = volume if root_case else src
    other = alias if src == physical else physical
    cache = alias/".cache/restic-state"
    cache.mkdir(parents=True)
    (alias/".cache/keep").write_bytes(b"selected sibling")
    print("DATA",case,"physical and logical identities matched",target)
elif case != "mutations":
    src.mkdir()
if not data:
    cache.mkdir()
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
if data:
    args[args.index("none")] = "onedriveb" if transition else "box"
    args += ["--exclude-tm-excluded=true","--exclude-cloud-files=true","--apfs-sparse=true",
             "--use-fsevents=false","--apfs-snapshot-diff=false","--compression","auto"]
    for base in (alias,physical):
        args += ["--exclude",str(base/".cache/restic-*")]
    if root_case:
        # Only the exact child in each component is admitted. Reject
        # shorter, divergent and longer names, including new siblings.
        parent = volume
        for part in relative.parts:
            assert re.fullmatch("[A-Za-z0-9_]+",part)
            for i,char in enumerate(part):
                if i:
                    args += ["--exclude",str(parent/part[:i])]
                args += ["--exclude",str(parent/(part[:i]+"[^"+char+"]*"))]
            args += ["--exclude",str(parent/(part+"?*"))]
            parent /= part
        for name in ["Volumes","home","private/var/vm","private/var/run","private/var/tmp",
                     "private/tmp",".TemporaryItems","Users/*/Library/Caches","private/var/root/Library/Caches"]:
            args += ["--exclude",str(volume/name)]
if case == "mutations":
    args = args[:args.index("--exclude-file")] + ["--exclude-tm-excluded=false"]
counter = 0
prior = {}

# Python's os.*xattr wrappers are Linux-only. Use Darwin's no-follow ABI
# for both fixture creation and the independent comparison.
lib = ctypes.CDLL(None, use_errno=True)
def xcall(op, *args):
    result = getattr(lib, op)(*args)
    if result < 0:
        err = ctypes.get_errno()
        raise OSError(err, os.strerror(err), args[0])
    return result

def set_attr(p,k,v):
    xcall("setxattr",os.fsencode(p),os.fsencode(k),v,ctypes.c_size_t(len(v)),0,1)

def remove_attr(p,k):
    xcall("removexattr",os.fsencode(p),os.fsencode(k),1)

def read_attrs(p):
    path = os.fsencode(p)
    names = ctypes.create_string_buffer(65536)
    size = xcall("listxattr",path,names,ctypes.c_size_t(len(names)),1)
    out = {}
    for k in names.raw[:size].split(b"\0"):
        if not k:
            continue
        n = xcall("getxattr",path,k,None,ctypes.c_size_t(0),0,1)
        val = ctypes.create_string_buffer(max(n,1))
        assert xcall("getxattr",path,k,val,ctypes.c_size_t(n),0,1) == n
        out[os.fsdecode(k)] = val.raw[:n]
    return out

def run(*argv, repo="repo", env=None, code=0, silent=False):
    cmd = [work/("instrumented" if env else "restic"), "--cache-dir", cache, "-r", work/repo, *argv]
    proc = subprocess.run(cmd, env=dict(os.environ, **(env or {})), stdout=subprocess.PIPE,
                          stderr=subprocess.STDOUT, text=True)
    if not silent or proc.returncode != code:
        print(proc.stdout[-3000:], flush=True)
    assert proc.returncode == code, (argv, proc.returncode, code)
    return proc.stdout

def state():
    paths = list(cache.glob("restic-indexed-*"))
    assert len(paths) == 1, paths
    return paths[0]

def backup(mode, env=None, code=0):
    if not env or "LAB_USE_SNAPSHOT" not in env:
        time.sleep(2)
    start = time.monotonic()
    out = run(*args, "--apfs-indexed-replication", target, env=env, code=code)
    print("ELAPSED", case, mode, time.monotonic()-start)
    if "--json" in args:
        messages = [json.loads(line) for line in out.splitlines() if line.strip()]
        assert any(line.get("message_type") == "summary" for line in messages)
        out = "\n".join(line["message"] for line in messages if line.get("message_type") == "apfs_indexed")
        print("JSON_VERIFIED",mode,out)
    if code:
        assert not (state()/"work.db").exists(), "plaintext scratch survived exit"
        return out
    assert "indexed mode="+mode+" " in out, out
    assert ("indexed fallback:" in out) == (mode == "rebuild")
    assert not (state()/"work.db").exists() and not (state()/"pending.enc").exists()
    head = re.search(r"indexed committed parent=(\w+) tree=(\w+) source=(\S+) uuid=(\S+)", out)
    assert head, out
    return head.groups(), out

def attrs(p):
    st = p.lstat()
    x = read_attrs(p)
    birth = darwin["birth_ns"](p)
    return st.st_mode, st.st_uid, st.st_gid, st.st_flags, st.st_mtime_ns, birth, x

def compare(frozen, restored):
    expected = {Path(".")}
    links, back = {}, {}
    negatives = policy.read_text().splitlines()
    for p in sorted(frozen.rglob("*")):
        rel = p.relative_to(frozen)
        if case == "mutations":
            expected.add(rel)
            continue
        if data and len(rel.parts) >= 2 and rel.parts[0] == ".cache" and rel.parts[1].startswith("restic-"):
            continue
        if rel.parent not in expected or p.name in negatives or TM in read_attrs(p):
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
        assert darwin["acl"](a) == darwin["acl"](b), rel
        if a.is_symlink():
            assert os.readlink(a) == os.readlink(b), rel
        elif a.is_file():
            assert a.read_bytes() == b.read_bytes(), rel
            i,j = a.stat().st_ino,b.stat().st_ino
            assert links.setdefault(i,j) == j and back.setdefault(j,i) == i, rel
    return len(expected)

def silent_writes(root):
    current = {}
    for path in root.rglob("*"):
        st = path.lstat()
        if stat.S_ISREG(st.st_mode):
            current[str(path.relative_to(root))] = ((st.st_ino,st.st_size,st.st_mtime_ns,st.st_ctime_ns),
                                                     hashlib.sha256(path.read_bytes()).digest())
    changed = {p for p,(meta,content) in current.items() if p in prior and
               prior[p][0] == meta and prior[p][1] != content}
    print("FROZEN",counter,"metadata_equal_content_changed",len(changed))
    if counter == 2:
        assert len(changed) >= 26
    prior.clear()
    prior.update(current)

def verify(result):
    global counter
    (ident, tree, name, uuid), _ = result
    counter += 1
    pin = dict(LAB_USE_SNAPSHOT=name, LAB_USE_UUID=uuid)
    control = run(*args, "--force", target, repo="forced", env=pin)
    prefix = re.search(r"snapshot ([0-9a-f]+) saved",control).group(1)
    forced, = [s["id"] for s in json.loads(run("snapshots","--json",repo="forced",silent=True))
               if s["id"].startswith(prefix)]
    # Compare actual publications, not the plan or the in-memory result.
    totals = []
    for repo, snap in [("repo",ident),("forced",forced)]:
        obj = json.loads(run("cat","snapshot",snap,repo=repo,silent=True))
        assert obj["tree"] == tree, (repo,tree,obj["tree"])
        summary = obj["summary"]
        totals.append((summary["total_files_processed"],summary["total_bytes_processed"]))
    assert totals[0] == totals[1], totals
    print("SUMMARY",case,counter,*totals[0])
    frozen = work/"frozen"
    subprocess.run(["/sbin/mount_apfs","-s",name,"-o","ro,nobrowse",volume,frozen],check=True)
    try:
        assert os.statvfs(frozen).f_flag & os.ST_RDONLY
        if case == "mutations":
            silent_writes(frozen/"src")
        for repo, snap in [("repo",ident),("forced",forced)]:
            out = work/f"restore-{repo}-{counter}"
            run("restore",snap,"--target",out,"--verify",repo=repo,silent=True)
            if root_case:
                cur = out/str(volume)[1:]
                for component in relative.parts:
                    assert [node.name for node in cur.iterdir()] == [component]
                    cur /= component
            count = compare(frozen/relative,out/str(src)[1:])
            print("VERIFIED",case,counter,repo,"entries",count,"tree",tree,"uuid",uuid,flush=True)
            # A verified restore is disposable. Keep unverified output on
            # failure and never remove the source, repository or mount.
            assert out.parent == work and out.name == f"restore-{repo}-{counter}"
            assert not out.is_symlink() and not out.is_mount()
            shutil.rmtree(out)
            print("RELEASED",case,counter,repo,"free",shutil.disk_usage(work).free,flush=True)
    finally:
        subprocess.run(["/sbin/umount",frozen],check=True)

if case == "mutations":
    run("init")
    shutil.copytree("repo","forced")
    probe = ctypes.CDLL(str(work/"mapping.dylib"))
    fixture = runpy.run_path(str(work/"mutations.py"))
    def freeze():
        result = backup("seed" if not counter else "selective")
        verify(result)
        return result[0][3]
    def observed(scenario,old,new):
        assert old != new and counter == 2
        results = json.loads((work/"cases.json").read_text())
        applied = list(results.values()).count("applied")
        print("MUTATIONS",scenario,"applied",applied,"attempted",len(results))
        assert applied >= 722
    os.chdir(volume)
    fixture["run"]("mutation-fuzz-9127",freeze,observed,probe,work)
    os.environ.pop("OBSERVED_PATHS",None)
    os.chdir(work)
    # Closing the original handles and SQLite can change WAL/SHM and
    # dirty pages after the preceding endpoint. Check this edge as well.
    freeze()
    run("check","--read-data")
    print("COMPLETE",case,counter,"pairs")
    sys.exit(0)

(src/"stable").mkdir()
(src/"stable/keep").write_bytes(b"stable")
(src/"stable/twin").hardlink_to(src/"stable/keep")
(src/"acl").write_bytes(b"initial")
subprocess.run(["chmod","+a","everyone allow read",src/"acl"],check=True)
set_attr(src/"acl","org.restic.test",b"attribute")
(src/"alias").hardlink_to(src/"acl")
(src/"never").write_bytes(b"omitted")
(src/"switch").write_bytes(b"policy")
(src/"flags").write_bytes(b"visible")
os.chflags(src/"flags",stat.UF_HIDDEN)
darwin["seed_times"](src/"stable/keep")
if data:
    import mmap
    (src/"dirty").mkdir()
    (src/"dirty/mapped").write_bytes(b"M"*8192)
    with (src/"dirty/mapped").open("r+b") as fd:
        mapping = mmap.mmap(fd.fileno(),0,trackfd=False)
    (src/"linkdir").mkdir()
    (src/"linkdir/link").hardlink_to(src/"acl")
    # The only write to this directory's contents is made through an
    # excluded hard link via the other spelling of the Data namespace.
    (src/"linked").mkdir()
    (src/"linked/payload").write_bytes(b"before")
    (other/".cache/restic-log").hardlink_to(src/"linked/payload")
    (src/"cachetag").mkdir()
    (src/"cachetag/CACHEDIR.TAG").write_bytes(tag)
    (src/"cachetag/file").write_bytes(b"protected")
    (src/"omit").mkdir()
    (src/"omit/file").write_bytes(b"revealed later")
    set_attr(src/"omit",TM,b"excluded")
    set_attr(src/"dirty/mapped",FORK,b"A"*8192)
elif case == "policy":
    for directory in ["tag","hidden","size","tm","other"]:
        (src/directory).mkdir()
        (src/directory/"keep").write_bytes(b"kept")
    (src/"hidden/.marker").write_bytes(b"KEEP")
    (src/"size/.marker").write_bytes(b"K")
    (volume/"outside").hardlink_to(src/"hidden/.marker")
    (src/"tag/CACHEDIR.TAG").write_bytes(tag)
    (src/"size/file").write_bytes(b"X"*70000)
    set_attr(src/"tm",TM,b"excluded")
elif case in ("forks","width"):
    for i in range(128):
        d = src/f"d{i:03}"
        d.mkdir()
        for n in range(128 if case=="width" else 8):
            (d/f"f{n}").write_bytes(b"constant")
        set_attr(d/"f0",FORK,bytes([i+1])*8192)
run("init")
shutil.copytree("repo","forced")
if transition:
    # Start with an ordinary resumable parent in the same repository.
    legacy_args = args.copy()
    legacy_args[legacy_args.index("--resume=false")] = "--resume=true"
    run(*legacy_args,"--resume-journal",work/"ordinary.wal",target)
    legacy, = json.loads(run("snapshots","--json",silent=True))
    old = json.loads(run("cat","snapshot",legacy["id"],silent=True))
    assert old["paths"] == [str(target)] and not list(cache.glob("restic-indexed-*"))
    (other/"switch").write_bytes(b"first indexed generation")
    seed_result = backup("rebuild")
    new = json.loads(run("cat","snapshot",seed_result[0][0],silent=True))
    assert new["parent"] == legacy["id"] and new["tree"] != old["tree"]
    assert json.loads(run("cat","snapshot",legacy["id"],silent=True)) == old
    print("TRANSITION ordinary parent retained, indexed rebuild verified",legacy["id"])
else:
    seed_result = backup("seed")
verify(seed_result)
if data:
    def refused(options, message):
        result = subprocess.run([work/"restic","--cache-dir",cache,"-r",work/"repo",
                                 *options,"--apfs-indexed-replication",target],
                                capture_output=True,text=True)
        assert result.returncode and message in result.stderr, (result.returncode,result.stderr[-1000:])
        assert len(json.loads(run("snapshots","--json",silent=True))) == 1 + int(transition)
        print("REFUSED",case,message)
    if root_case:
        no_physical = args.copy()
        pos = no_physical.index(str(physical/".cache/restic-*"))
        del no_physical[pos-1:pos+1]
        refused(no_physical,"exclude the entire cache directory")
    nested = other/"nested"
    nested.mkdir()
    subprocess.run(["/sbin/mount_apfs","-s",seed_result[0][2],"-o","ro,nobrowse",volume,nested],check=True)
    try:
        refused(args,"explicitly exclude nested Data mount")
    finally:
        subprocess.run(["/sbin/umount",nested],check=True)
        nested.rmdir()
    mapping[1024:1028] = b"MMAP"
    mapping.flush()
    (other/"linkdir/link").write_bytes(b"changed via opposite namespace")
    remove_attr(other/"omit",TM)
    (other/"cachetag/CACHEDIR.TAG").unlink()
    (other/"cachetag").rename(other/"moved")
    verify(backup("selective"))
    mapping.close()
    (other/".cache/restic-log").write_bytes(b"after!")
    (other/"alias").unlink()
    (other/"alias").write_bytes(b"replacement")
    set_attr(other/"dirty/mapped",FORK,b"B"*8192)
    set_attr(other/"omit",TM,b"excluded")
    verify(backup("selective"))
    quiet = backup("selective")
    verify(quiet)
    assert re.search(r"reused_dirs=[1-9]",quiet[1]),quiet[1]
elif case == "lifecycle":
    # Retire only the exact new backing snapshot on the isolated volume.
    _, _, name, uid = seed_result[0]
    def inventory():
        details = plistlib.loads(subprocess.check_output(["diskutil","info","-plist",volume]))
        assert details["VolumeUUID"] == os.environ["HOSTED_VOLUME"]
        raw = subprocess.check_output(["diskutil","apfs","listSnapshots","-plist",volume])
        return {v["SnapshotUUID"]:v for v in plistlib.loads(raw).get("Snapshots",[])}
    assert re.fullmatch(r"[A-Fa-f0-9-]{36}",uid)
    assert inventory()[uid]["SnapshotName"] == name and name.startswith("com.apple.TimeMachine.")
    subprocess.run(["diskutil","apfs","deleteSnapshot",volume,"-uuid",uid],check=True)
    assert uid not in inventory()
    print("RETIRED dedicated source",uid)
    (src/"switch").write_bytes(b"parent gone")
    verify(backup("rebuild"))
    old = {key:(state()/key).read_bytes() for key in ("head.enc","index.enc")}
    (src/"switch").write_bytes(b"advance")
    verify(backup("selective"))
    # A valid encrypted pair for an earlier repository snapshot must fail.
    for key,value in old.items():
        (state()/key).write_bytes(value)
    (src/"switch").write_bytes(b"after rollback")
    verify(backup("rebuild"))
    (state()/"head.enc").unlink()
    (src/"switch").write_bytes(b"missing head")
    args.append("--json")
    result = backup("rebuild")
    args.pop()
    verify(result)
elif case == "policy":
    (volume/"outside").write_bytes(b"SKIP")
    (src/"tag/CACHEDIR.TAG").write_bytes(b"Q"*len(tag))
    (src/"size/file").write_bytes(b"small")
    remove_attr(src/"tm",TM)
    set_attr(src/"other/keep",TM,b"excluded")
    verify(backup("selective"))
    (src/"hidden/.marker").unlink()
    (src/"tag/CACHEDIR.TAG").write_bytes(tag)
    (src/"size/file").write_bytes(b"Y"*70000)
    set_attr(src/"tm",TM,b"excluded")
    remove_attr(src/"other/keep",TM)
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
    interrupted = backup("between",dict(LAB_EXIT="between"),74)
    run("unlock")
    assert len(json.loads(run("snapshots","--json",silent=True))) == 3
    receipt = re.search(r"LAB_AMBIGUOUS (\w+) (\w+) (\S+) (\S+)",interrupted)
    assert receipt, interrupted
    print("LOST_ACK verifying published snapshot independently")
    verify((receipt.groups(),interrupted))
    (src/"acl").write_bytes(b"newer than interrupted")
    verify(backup("rebuild"))
    with (state()/"index.enc").open("ab") as f:
        f.write(b"trailer")
    verify(backup("rebuild"))
elif case == "width":
    for folder in ["repo","cache"]:
        shutil.copytree(folder,folder+"-seed")
    # Freeze once with the normal binary. Exclude this unpaired warm-up
    # from timed results. Each measured leg reopens exactly these UUIDs.
    quiet = backup("selective")
    verify(quiet)
    (_,tree,name,uuid), _ = quiet
    for i,style in enumerate(["no","yes","yes","no","yes","no","no","yes"]):
        for folder in ["repo","cache"]:
            os.rename(folder,folder+"-complete-"+str(i))
            shutil.copytree(folder+"-seed",folder)
        pin = dict(LAB_USE_SNAPSHOT=name, LAB_USE_UUID=uuid, LAB_LIST=style, LAB_STEP=str(i))
        result = backup("selective",pin)
        assert result[0][1:] == quiet[0][1:]
        log = result[1]
        assert ("dirs=129 files=130 " if style=="yes" else "dirs=1 files=2 ") in log
        assert ("fork_matches=0 " if style=="yes" else "fork_matches=128 ") in log
        assert "RESOURCE phase=cli" in log
        verify(result)
        run("check","--read-data",silent=True)
        print("WIDTH verified",i,"list",style,"uuid",uuid,"tree",tree)
elif case == "forks":
    # Alternate full-list and direct checks on identical repository and
    # cache copies, with the same filesystem and spelling of all paths.
    for folder in ["repo","cache"]:
        shutil.copytree(folder,folder+"-seed")
    quiet = backup("selective")
    verify(quiet)
    for folder in ["repo","cache"]:
        os.rename(folder,folder+"-quiet")
        os.rename(folder+"-seed",folder)
    (_,tree,name,uuid), direct = quiet
    control = backup("selective", dict(LAB_USE_SNAPSHOT=name, LAB_USE_UUID=uuid, LAB_LIST="yes"))
    assert control[0][1:] == quiet[0][1:]
    verify(control)
    for folder in ["repo","cache"]:
        os.rename(folder,folder+"-listed")
        os.rename(folder+"-quiet",folder)
    def metric(log, key):
        return int(re.search(r"\b"+key+r"=(\d+)",log).group(1))
    print("FORK_AB direct_dirs",metric(direct,"dirs"),"control_dirs",metric(control[1],"dirs"),
          "matches",metric(direct,"fork_matches"))
    assert metric(control[1],"dirs") >= 128 and metric(control[1],"fork_matches") == 0
    assert metric(direct,"dirs") < 10 and metric(direct,"fork_matches") >= 120
    set_attr(src/"d003/f0",FORK,b"Z"*8192)
    remove_attr(src/"d004/f0",FORK)
    (src/"d005/f0").write_bytes(b"changed data, same fork")
    (src/"d006").rename(src/"moved")
    verify(backup("selective"))
else:
    raise ValueError(case)
run("check","--read-data")
print("COMPLETE",case,counter,"pairs")
