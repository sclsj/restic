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
    if os.Getenv("COST_MODE") != "access" && os.Getenv("COST_MODE") != "both" { s.policy.AccessMatch=nil }
    switch os.Getenv("COST_MODE") {
    case "access": s.policy.RefreshWatch=false; s.policy.AttributesMatch=nil
    case "base": s.policy.RefreshWatch=false; s.policy.AttributesMatch=nil
    case "refresh": s.policy.AttributesMatch=nil
    case "digest": s.policy.RefreshWatch=false
    }
"""))
TOGGLE
go build -o "$work/instrumented" ./cmd/restic''')
p=src/"process.py"
edit(p,"if p.is_file() and p.stat().st_size > 65536:",'if p.is_file() and p.stat().st_size > (2097152 if case=="access" else 65536):')
edit(p,'elif case in ("forks","width"):', '''elif case in ("attributes","pressure","access"):
    import mmap
    groups={"attributes":8, "pressure":256, "access":24}[case]
    if case=="access":
        args[args.index("64k")]="2m"
    for i in range(groups):
        d=src/("d%04d"%i)
        d.mkdir()
        for j in range(16):
            f=d/("f%02d"%j)
            f.write_bytes(hashlib.shake_256(str((i,j)).encode()).digest(1048576 if case=="access" else 49152))
            if case=="access":
                os.utime(f,(1510000000,1510000000))
                continue
            set_attr(f,"org.restic.label",b"a"+bytes([j])*71)
            if j%3==0:
                set_attr(f,"org.restic.second",b"b"*1024)
    if case=="access":
        with (src/"d0000/f00").open("r+b") as file:
            dirty=mmap.mmap(file.fileno(),0,trackfd=False)
        os.utime(src/"d0000/f00",(1510000000,1510000000))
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
edit(p,'elif case == "forks":','''elif case in ("attributes","pressure","access"):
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
    if case=="access":
        changes=0
        for f in sorted(src.glob("d*/f*")):
            old=f.stat()
            with f.open("rb") as h:
                assert len(h.read(1))==1
            new=f.stat()
            changes+=old.st_atime_ns!=new.st_atime_ns and old.st_ctime_ns==new.st_ctime_ns
        dirty[4096:8192]=b"D"*4096
        dirty.flush()
        dirty.close()
        os.rename(src/"d0000/f01",src/"d0000/renamed")
        set_attr(src/"d0000/f02","org.restic.new",b"side change")
        os.link(src/"d0000/f03",src/"changed-links")
        print("ACCESS_TOUCH",changes,"of",groups*16,flush=True)
        os.sync()
    warm=backup("selective")
    verify(warm)
    (_,tree,name,uuid),_=warm
    styles=["base","refresh","digest","both"]
    if case=="access":
        styles=["base","access","access","base"]
    elif case=="pressure":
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
        print("READ_COST",case,i,style,"attrs",metric("attr_matches"),"refreshed",metric("watch_data_reused"),"saved",metric("watch_bytes"),"access",metric("access_reused"),"access_bytes",metric("access_bytes"),"dirs",metric("dirs"),"files",metric("files"),flush=True)
        if style=="access":
            print("ACCESS_RESULT",changes,metric("access_reused"),metric("access_bytes"),flush=True)
            assert metric("access_reused")<=groups*16-4
        if style=="base":
            assert metric("attr_matches")==metric("watch_data_reused")==metric("access_reused")==0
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
# Use the release comparison's split-clone case without its packaging edits.
if os.environ["SCENARIO"]=="split-map":
    release=Path("packaging/macos/replication/v3/prepare.py").read_text()
    split=release[release.index('edit("process.py", \'elif case == "policy":'):]
    def apply(name,old,new):
        edit(src/name,old,new)
    exec(split,{"edit":apply})

if os.environ["SCENARIO"]=="access":
    edit(f,'sudo -n diskutil enableOwnership "$volume"','''# Only the just-created, empty scratch volume. No snapshots exist yet.
test "$volume" = /Volumes/DeltaLabSource
dev=$(diskutil info -plist "$volume" | plutil -extract DeviceNode raw -)
scratch=$(diskutil info -plist "$volume" | plutil -extract VolumeUUID raw -)
[[ "$dev" =~ ^/dev/disk[0-9]+s[0-9]+$ && -n "$scratch" ]]
test "$(diskutil info -plist "$volume" | plutil -extract APFSContainerReference raw -)" = "$container"
sudo -n diskutil unmount "$dev"
sudo -n diskutil mount -mountOptions strictatime "$dev"
test "$(diskutil info -plist "$volume" | plutil -extract VolumeUUID raw -)" = "$scratch"
test "$(diskutil info -plist "$volume" | plutil -extract MountPoint raw -)" = "$volume"
sudo -n diskutil enableOwnership "$volume"
/sbin/mount | grep -F "$dev on $volume ("''')
    edit(p,'        changes=0','''        print("MOUNT_FLAGS",hex(os.statvfs(volume).f_flag),flush=True)
        changes=0
        fresh=0
        touched=0''')
    edit(p,'            changes+=old.', '''            fresh+=old.st_atime_ns==1510000000000000000
            touched+=old.st_atime_ns!=new.st_atime_ns
            changes+=old.''')
    edit(p,'        print("ACCESS_TOUCH",changes,"of",groups*16,flush=True)','''        print("ACCESS_TOUCH",changes,"of",groups*16,"old",fresh,"any_change",touched,flush=True)''')
    edit(p,'        for folder in ["repo","cache"]:\n            shutil.rmtree(folder+"-old-"+str(i))','''        if case=="access" and style=="access":
            assert metric("access_reused")>0, "no positive reuse, do not credit speed"
        for folder in ["repo","cache"]:
            shutil.rmtree(folder+"-old-"+str(i))''')
