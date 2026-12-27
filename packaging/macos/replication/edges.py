"""Executed using the existing native_matrix snapshot driver in a hosted VM."""
import mmap
def putattr(file,key,value):
    if libc.setxattr(os.fsencode(file),os.fsencode(key),value,ctypes.c_size_t(len(value)),0,0):
        raise OSError(ctypes.get_errno(),"setxattr",str(file))
def dropattr(file,key):
    if libc.removexattr(os.fsencode(file),os.fsencode(key),0):
        raise OSError(ctypes.get_errno(),"removexattr",str(file))
root=Path("src")
for n in ("quiet","parent","forks"):
    (root/n).mkdir(parents=True)
    for j in range(48):
        (root/n/f"quiet-{j}").write_bytes(b"unchanged")
if name=="unexclude":
    d=root/"parent"/"tree"
    d.mkdir()
    (d/"inside").write_bytes(b"read after exclusion removed")
    p=root/"parent"/"file"
    p.write_bytes(b"also invisible in A")
    tag="com.apple.metadata:com_apple_backup_excludeItem"
    for q in (d,p):putattr(q,tag,b"excluded")
    a=snapshot()
    for q in (d,p):dropattr(q,tag)
    b=snapshot()
    print("POLICY removed=2 previously_unselected=3")
else:
    p=root/"forks"/"file"
    p.write_bytes(b"unmodified ordinary fork")
    suffix="/..namedfork/rsrc"
    if name=="forkids":
        z=snapshot()
        os.environ.update(ZERO_NAME=z["SnapshotName"],ZERO_UUID=z["SnapshotUUID"])
        for j in range(64):
            d=root/"forks"/f"bucket-{j}"
            d.mkdir()
            other=d/"sibling"
            other.write_bytes(b"same data fork")
            with open(str(other)+suffix,"wb") as f:f.write(bytes([j])*131072)
    with open(str(p)+suffix,"wb") as f:f.write(b"F"*131072)
    a=snapshot()
    with open(str(p)+suffix,"r+b",buffering=0) as f:
        m=mmap.mmap(f.fileno(),0,access=mmap.ACCESS_WRITE,trackfd=False)
    m[45057]^=255
    b=snapshot()
    m.close()
    x,y=[pins[s["SnapshotUUID"]][1]/str(p.absolute()).lstrip("/") for s in (a,b)]
    assert x.read_bytes()==y.read_bytes()
    before,after=[Path(str(f)+suffix).read_bytes() for f in (x,y)]
    assert before[45057]!=after[45057]
    print("FORK bytes_changed",sum(u!=v for u,v in zip(before,after)),"stat_equal",all(getattr(x.stat(),k)==getattr(y.stat(),k) for k in ("st_ino","st_size","st_mtime_ns","st_ctime_ns")))
pair(name,a,b)
