# Four endpoints. B creates a split clone and links that cannot exist in the A index.
# C changes only mapped bytes on the new stream, plus a preexisting resource fork.
# D has no intentional writes. No names are sent to the planner.
import mmap
root=Path("src")
for i in range(128):
    d=root/f"group-{i:03d}"
    d.mkdir(parents=True)
    for j in range(16):
        (d/f"f{j}").write_bytes(bytes([i,j]))
p=root/"group-000"/"base"
p.write_bytes(b"B"*131072)
fork=root/"group-001"/"resource"
fork.write_bytes(b"normal")
suffix="/..namedfork/rsrc"
with open(str(fork)+suffix,"wb") as f:f.write(b"R"*131072)
toggle=root/"group-002"/"hidden"
toggle.mkdir()
(toggle/"inside").write_bytes(b"recover")
tag=b"com.apple.metadata:com_apple_backup_excludeItem"
assert libc.setxattr(os.fsencode(toggle),tag,b"1",ctypes.c_size_t(1),0,0)==0
a=snapshot()
assert libc.removexattr(os.fsencode(toggle),tag,0)==0
q=root/"group-003"/"split"
assert libc.clonefile(os.fsencode(p),os.fsencode(q),0)==0
with q.open("r+b",buffering=0) as f:f.write(b"split")
os.link(q,root/"group-004"/"alias")
(root/"group-005").rename(root/"moved")
(root/"group-006"/"f1").unlink()
b=snapshot()
maps=[]
for n in (str(q),str(fork)+suffix,str(root/"moved"/"f3")):
    with open(n,"r+b",buffering=0) as f:
        m=mmap.mmap(f.fileno(),0,access=mmap.ACCESS_WRITE,trackfd=False)
    m[len(m)//2]^=255
    maps.append(m)
c=snapshot()
for n in (str(q),str(fork)+suffix,str(root/"moved"/"f3")):
    old,new=[pins[s["SnapshotUUID"]][1]/str(Path(n).absolute()).lstrip("/") for s in (b,c)]
    assert new.read_bytes()!=old.read_bytes()
d=snapshot()
for m in maps:m.close()
env={"MATRIX_MOUNTS":str(mounts)}
for label,s in zip("ABCD",(a,b,c,d)):
    env[label+"_NAME"]=s["SnapshotName"]
    env[label+"_UUID"]=s["SnapshotUUID"]
invoke("TestShadowChain","chain",**env)
