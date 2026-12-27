import mmap
root=Path("src")
root.mkdir()
mappings=[]
files=[]
for kind in ("plain","original","copy","shared","links"):
    d=root/kind
    d.mkdir()
    p=d/"base"
    p.write_bytes(os.urandom(1<<20))
    if kind!="plain":
        q=d/"clone"
        assert libc.clonefile(os.fsencode(p),os.fsencode(q),0)==0
        if kind!="original":p=q
        if kind!="shared":
            with p.open("r+b",buffering=0) as f:f.write(b"split before A")
    if kind=="links":os.link(p,d/"other")
    files.append(p)
a=snapshot()
for p in files:
    with p.open("r+b",buffering=0) as f:
        m=mmap.mmap(f.fileno(),0,access=mmap.ACCESS_WRITE,trackfd=False)
    m[393241]^=255
    mappings.append(m)
b=snapshot()
for m in mappings:m.close()
for p in files:
    x,y=[pins[s["SnapshotUUID"]][1]/str(p.absolute()).lstrip("/") for s in (a,b)]
    v=bytearray(x.read_bytes())
    v[393241]^=255
    assert v==y.read_bytes()
print("SPLIT_CHANGED",len(files))
pair(name,a,b)
