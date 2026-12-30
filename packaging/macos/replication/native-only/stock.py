"""Independent unmodified upstream CLI, after each candidate has finished."""
import hashlib, json
assert os.environ["GITHUB_ACTIONS"]=="true" and os.environ["RESTIC_EPHEMERAL_MAC"]=="1"
stock_dir=Path(tempfile.mkdtemp(dir=runner))
stock_env=dict(os.environ,RESTIC_PASSWORD="synthetic-test-only")
def cli(*args,cwd=None):
    return subprocess.check_output([runner/"stock-cli","--no-cache","-r",stock_dir/"repo",*args],cwd=cwd,env=stock_env,text=True)
cli("init")
stock_parent=None
stock_forks={}
def fork_hash(p):
    try:
        return hashlib.sha256(Path(str(p)+"/..namedfork/rsrc").read_bytes()).hexdigest()
    except FileNotFoundError:
        return "-"
def stock_backup(label,endpoint):
    global stock_parent,stock_forks
    here=pins[endpoint["SnapshotUUID"]][1]/Path.cwd().relative_to(volume)
    assert os.statvfs(here).f_flag & os.ST_RDONLY
    parent=["--parent",stock_parent] if stock_parent else []
    report=[json.loads(x) for x in cli("backup","--json",*parent,"src",cwd=here).splitlines()]
    summary,=[r for r in report if r["message_type"]=="summary"]
    sn=summary["snapshot_id"]
    item=json.loads(cli("cat","snapshot",sn))
    if stock_parent:
        assert item["parent"].startswith(stock_parent) and summary["files_unmodified"]>100
    stock_parent=sn
    target=stock_dir/label
    cli("restore",sn,"--target",target,"--verify")
    src=here/"src"
    dst=target/"src"
    names={p.relative_to(src) for p in src.rglob("*")}
    assert names=={p.relative_to(dst) for p in dst.rglob("*")}
    forks={}
    changed=0
    stale=[]
    fork_bad=[]
    for name in sorted(names):
        path=src/name
        if not path.is_file():continue
        if path.read_bytes()!=(dst/name).read_bytes():stale.append(str(name))
        expected=fork_hash(path)
        got=fork_hash(dst/name)
        if got!=expected:fork_bad.append(str(name))
        forks[name]=expected
        if name in stock_forks and stock_forks[name]!=expected and expected!="-":
            changed+=1
            if label in ("C","E") or (root/"third").exists() or expected!=got:
                print("STOCK_FORK",f"phase={label} path=/src/{name} old={stock_forks[name]} expected={expected} restored={got}",flush=True)
    # Dumps read bytes stored under each individual path. A hard-link
    # restore can otherwise hide a stale alias via the order of creation.
    for idx in (() if label=="A" else range(12)):
        for group in ("right","swapped" if label=="B" else "left"):
            name=f"{group}/{idx}"
            if not (src/name).is_file():continue
            saved=subprocess.check_output([runner/"stock-cli","--no-cache","-r",stock_dir/"repo","dump",sn,"/src/"+name],env=stock_env)
            current=(src/name).read_bytes()
            print("DUMP",f"phase={label} path=/src/{name} upstream_archive_fresh={saved==current} upstream_restore_fresh={(dst/name).read_bytes()==current}",flush=True)
    stock_forks=forks
    print("UPSTREAM",f"phase={label} snapshot={sn} unmodified={summary['files_unmodified']} files={len(forks)} changed_forks={changed} stale_data={stale} stale_forks={fork_bad}",flush=True)
