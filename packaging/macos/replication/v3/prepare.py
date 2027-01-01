"""Adapt only the disposable hosted test driver, never the candidate binary."""
from pathlib import Path
import os

assert __debug__ and os.environ["RUNNER_ENVIRONMENT"] == "github-hosted"
cli = Path("packaging/macos/replication/cli")

def edit(name, old, new):
    path = cli/name
    body = path.read_text()
    assert body.count(old) == 1, (name,old)
    path.write_text(body.replace(old,new))

edit("run.sh",'go build -o "$work/restic" ./cmd/restic','''install -m 0755 "$GITHUB_WORKSPACE/package/restic-macos" "$work/restic"
cmp "$GITHUB_WORKSPACE/package/restic-macos" "$work/restic"
codesign --verify --strict --all-architectures "$work/restic"
echo "V3_BINARY $(shasum -a 256 "$work/restic" | cut -d' ' -f1)"
if [[ "$SCENARIO" == data-transition ]]; then
  install -m 0755 "$GITHUB_WORKSPACE/package/stable2" "$work/stable2"
  test -x "$(command -v rclone)"
  install -m 0755 "$(command -v rclone)" "$work/rclone"
fi''')
# Both repository roots resolve to fixed job-owned local directories. A
# fresh empty config prevents remote/profile discovery by the helper.
edit("process.py",'def run(*argv, repo="repo", env=None, code=0, silent=False):','''def backend(repo):
    assert repo in ("repo","forced")
    if not transition:
        return ["-r", work/repo]
    return ["-o", "rclone.program="+str(work/"rclone"), "-r", "rclone:"+str(work/repo)]

if transition:
    os.environ["RCLONE_CONFIG"] = "/dev/null"
    print("V3_LOCAL_RCLONE stable2-parent")

def run(*argv, repo="repo", env=None, code=0, silent=False, legacy=False):''')
edit("process.py",'work/("instrumented" if env else "restic"), "--cache-dir", cache, "-r", work/repo',
     'work/("stable2" if legacy else "instrumented" if env else "restic"), "--cache-dir", cache, *backend(repo)')
edit("process.py",'run(*legacy_args,"--resume-journal",work/"ordinary.wal",target)',
     'run(*legacy_args,"--resume-journal",work/"ordinary.wal",target,legacy=True)')
edit("process.py",'work/"restic","--cache-dir",cache,"-r",work/"repo",',
     'work/"restic","--cache-dir",cache,*backend("repo"),')
edit("process.py",'    if root_case:\n        no_physical', '''    if transition:
        refused(legacy_args,"--resume=false")
        print("V3_INCOMPATIBLE_WAL_REFUSED")
    if root_case:
        no_physical''')
# Test old readers independently in the ordinary-parent migration case.
edit("process.py",'    frozen = work/"frozen"', '''    if transition:
        old_view = json.loads(run("cat","snapshot",ident,legacy=True,silent=True))
        assert old_view["tree"] == tree
    frozen = work/"frozen"''')
edit("process.py",'            print("RELEASED",case,counter,repo,"free",shutil.disk_usage(work).free,flush=True)', '''            print("RELEASED",case,counter,repo,"free",shutil.disk_usage(work).free,flush=True)
        if transition:
            out = work/f"stable2-restore-{counter}"
            run("restore",ident,"--target",out,"--verify",legacy=True,silent=True)
            cur = out/str(volume)[1:]
            for component in relative.parts:
                assert [node.name for node in cur.iterdir()] == [component]
                cur /= component
            assert compare(frozen/relative,cur) == count
            print("V3_STABLE2_RESTORE",counter,ident,tree,uuid,flush=True)
            assert out.parent == work and not out.is_symlink() and not out.is_mount()
            shutil.rmtree(out)''')

# Exercise the packaged restore with a restrictive umask. Applying this
# only to the child preserves the mutation fixture's original source modes.
edit("process.py", "proc = subprocess.run(cmd, env=dict(os.environ, **(env or {})),",
     '''proc = subprocess.run(cmd, umask=0o077 if argv[0]=="restore" and case in ("mutations","split-map") else -1,
                          env=dict(os.environ, **(env or {})),''')
edit("process.py", 'elif case == "policy":\n    for directory', '''elif case == "split-map":
    import mmap
    base = src/"original"
    base.write_bytes(b"A"*49152)
    (src/"twins").mkdir()
    (src/"mappings").mkdir()
    os.symlink("original",src/"symlink")
    maps = []
    for i in range(48):
        f = src/"mappings"/str(i)
        assert xcall("clonefile",os.fsencode(base),os.fsencode(f),0)==0
        assert f.stat().st_ino != base.stat().st_ino
        alias = src/"twins"/str(i)
        alias.hardlink_to(f)
        outside = volume/("external-"+str(i))
        outside.hardlink_to(f)
        with outside.open("r+b") as desc:
            m = mmap.mmap(desc.fileno(),0,trackfd=False)
        # Split only half before seeding. The rest split with B.
        if i%2==0:
            m[100:104]=b"seed"
            m.flush()
        maps.append(m)
    print("SPLIT_SEED clones=48 outside_aliases=48 closed_descriptors=48")
elif case == "policy":
    for directory''')
edit("process.py",'elif case == "lifecycle":\n    # Retire', '''elif case == "split-map":
    for stage,offset,value in [(1,18001,b"next"),(2,35001,b"last"),(3,2222,b"late")]:
        if stage==2:
            (src/"mappings").rename(src/"moved")
            # Replace one name while retaining the original through its
            # other alias and descriptorless mapping. No planner hints.
            for i in range(0,48,3):
                leaf=src/"twins"/str(i)
                leaf.unlink()
                leaf.write_bytes(b"new inode")
        # Half of both the pre-split and initially shared groups stay
        # dirty through capture. Syncing every mapping updated visible times.
        for i,m in enumerate(maps):
            m[offset:offset+4]=value
            if i%4>=2:
                m.flush()
        verify(backup("selective"))
    for m in maps:
        m.close()
    verify(backup("selective"))
    run("check","--read-data",repo="forced")
    print("SPLIT_DONE stages=3 mappings=48 replacements=16")
elif case == "lifecycle":
    # Retire''')
edit("process.py",'''        if case == "mutations":
            silent_writes(frozen/"src")''','''        if case == "mutations":
            silent_writes(frozen/"src")
        if case=="split-map":
            root=frozen/"src"
            group=root/("mappings" if counter<=2 else "moved")
            # Byte witnesses are inspected only after publication.
            for i in range(48):
                body=(group/str(i)).read_bytes()
                assert len(body)==49152
                for stage,off,word in [(1,18001,b"next"),(2,35001,b"last"),(3,2222,b"late")]:
                    assert body[off:off+4]==(word if counter>stage else b"AAAA")
            silent_writes(root)
            print("SPLIT_WITNESS",counter,"verified",48)''')
# APFS may update visible times on the first write. Require observed
# silent writes on at least one edge in the independent receipt verifier.
edit("process.py",'''    if counter == 2:
        assert len(changed) >= 26''','''    if counter == 2 and case=="mutations":
        assert len(changed) >= 26''')
