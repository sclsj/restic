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
