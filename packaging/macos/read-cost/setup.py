from pathlib import Path
import os
assert __debug__ and os.environ["RUNNER_ENVIRONMENT"]=="github-hosted"
src=Path("packaging/macos/replication/cli")
def edit(p,x,y):
    s=p.read_text()
    assert s.count(x)==1,(p,x)
    p.write_text(s.replace(x,y))
f=src/"run.sh"
edit(f,'go build -o "$work/instrumented" ./cmd/restic','''python3 - <<'TOGGLE'
from pathlib import Path
p=Path('cmd/restic/indexed_backup_darwin.go')
s=p.read_text()
line='s.policy.RefreshWatch = true'
assert s.count(line)==1
p.write_text(s.replace(line,line+"""
    switch os.Getenv("COST_MODE") {
    case "base": s.policy.RefreshWatch=false; s.policy.AttributesMatch=nil
    case "refresh": s.policy.AttributesMatch=nil
    case "digest": s.policy.RefreshWatch=false
    }
"""))
TOGGLE
go build -o "$work/instrumented" ./cmd/restic''')
p=src/"process.py"
edit(p,'elif case in ("forks","width"):', '''elif case in ("attributes","pressure"):
    import mmap
    groups=8 if case=="attributes" else 256
    for i in range(groups):
        d=src/("d%04d"%i)
        d.mkdir()
        for j in range(16):
            f=d/("f%02d"%j)
            f.write_bytes(hashlib.shake_256(str((i,j)).encode()).digest(49152))
            set_attr(f,"org.restic.label",b"a"+bytes([j])*71)
            if j%3==0:
                set_attr(f,"org.restic.second",b"b"*1024)
    if case=="attributes":
        d=src/"d0000"
        set_attr(d/"f02","org.restic.large",b"X"*32768)
        set_attr(d/"f03",FORK,b"X"*4096)
        (src/"outside-link").hardlink_to(d/"f04")
        (src/"pinned").write_bytes(b"p"*32768)
        set_attr(src/"pinned","org.restic.label",b"stable")
        with (src/"pinned").open("r+b") as file:
            held=mmap.mmap(file.fileno(),0,trackfd=False)
elif case in ("forks","width"):''')
edit(p,'elif case == "forks":','''elif case in ("attributes","pressure"):
    for folder in ["repo","cache"]:
        shutil.copytree(folder,folder+"-seed")
    if case=="attributes":
        held[4000:4100]=b"V"*100
        held.flush()
        d=src/"d0000"
        remove_attr(d/"f00","org.restic.second")
        set_attr(d/"f01","org.restic.label",b"b"+bytes([1])*71)
        set_attr(d/"f02","org.restic.large",b"Y"*32768)
        set_attr(d/"f03",FORK,b"Y"*4096)
        (src/"outside-link").write_bytes(b"alias")
        set_attr(d/"f05",TM,b"hidden")
        (d/"f06").unlink()
        (d/"f06").write_bytes(b"replacement")
        (d/"f07").write_bytes(b"changed")
        (d/"f08").rename(d/"moved")
        os.chflags(d/"f09",stat.UF_HIDDEN)
        (src/"d0001").rename(src/"renamed")
        (src/"d0002/.marker").write_bytes(b"SKIP")
        (src/"d0003/f10").write_bytes(b"new value")
    warm=backup("selective")
    verify(warm)
    (_,tree,name,uuid),_=warm
    styles=["base","refresh","digest","both"]
    if case=="pressure":
        styles+=list(reversed(styles))
    for i,style in enumerate(styles):
        for folder in ["repo","cache"]:
            os.rename(folder,folder+"-old-"+str(i))
            shutil.copytree(folder+"-seed",folder)
        result=backup("selective",dict(LAB_USE_SNAPSHOT=name,LAB_USE_UUID=uuid,LAB_STEP=str(i),LAB_LIST=style,COST_MODE=style))
        assert result[0][1:]==warm[0][1:]
        out=result[1]
        def metric(key):
            return int(re.search(r"\\b"+key+r"=(\\d+)",out).group(1))
        print("READ_COST",case,i,style,"attrs",metric("attr_matches"),"refreshed",metric("watch_data_reused"),"saved",metric("watch_bytes"),"dirs",metric("dirs"),"files",metric("files"),flush=True)
        if style=="base":
            assert metric("attr_matches")==metric("watch_data_reused")==0
        if style in ("digest","both"):
            assert metric("attr_matches")>=groups*7
        if style=="refresh":
            assert metric("watch_data_reused")>=groups*7
        assert "RESOURCE phase=cli" in out
        verify(result)
        run("check","--read-data",silent=True)
        for folder in ["repo","cache"]:
            shutil.rmtree(folder+"-old-"+str(i))
    if case=="attributes":
        held.close()
        verify(backup("selective"))
elif case == "forks":''')
