# Executed by the disposable hosted native_matrix driver inside its synthetic root.
import mmap
def putattr(file,key,value):
    if libc.setxattr(os.fsencode(file),os.fsencode(key),value,ctypes.c_size_t(len(value)),0,0):
        raise OSError(ctypes.get_errno(),"setxattr",str(file))
def dropattr(file,key):
    if libc.removexattr(os.fsencode(file),os.fsencode(key),0):
        raise OSError(ctypes.get_errno(),"removexattr",str(file))
root=Path("src")
off=Path("outside")
off.mkdir()
for n in ("quiet","from","to","left","right","move-in","move-out","attrs","acl-test","rename","wide","links","held","payload"):
    (root/n).mkdir(parents=True)
for tree in (root/"quiet",root/"left",root/"right",root/"move-out",off/"incoming",root/"from"):
    for i in range(12):
        d=tree/f"d{i}"
        d.mkdir(parents=True,exist_ok=True)
        (d/"same").write_bytes(str(tree).encode())
for i in range(8192):
    (root/"wide"/f"item{i:05d}").write_bytes(i.to_bytes(4,"little"))
base=root/"links"/"original"
base.write_bytes(b"A"*131072)
os.link(base,root/"from"/"alias")
os.link(base,off/"external")
os.link(base,root/"quiet"/"linked")
os.symlink("../wide/item00001",root/"rename"/"sym")
(root/"rename"/"lower").write_bytes(b"lower")
for n in ("resource","attr","drop","permissions"):
    p=root/"attrs"/n
    p.write_bytes(b"x")
for n in ("attr","drop"):
    putattr(root/"attrs"/n,"org.example.bulk",b"a"*32768)
with open(str(root/"attrs"/"resource")+"/..namedfork/rsrc","wb") as f:
    f.write(b"r"*98304)
acl=root/"acl-test"/"meta"
acl.write_bytes(b"unchanged")
split=root/"payload"/"split"
assert libc.clonefile(os.fsencode(base),os.fsencode(split),0)==0
with split.open("r+b",buffering=0) as f:f.write(b"split")
os.link(split,root/"held"/"other")
a=snapshot()
# Directory exchange with identical child names and differing bytes.
(root/"left").rename("stage")
(root/"right").rename(root/"left")
Path("stage").rename(root/"right")
(root/"from").rename(root/"to"/"moved")
(root/"move-out").rename(off/"outgoing")
(off/"incoming").rename(root/"move-in"/"tree")
(off/"external").unlink()
(root/"to"/"moved"/"alias").unlink()
os.link(base,root/"held"/"new-alias")
(root/"rename"/"lower").rename(root/"rename"/"LOWER")
(root/"rename"/"sym").unlink()
os.symlink("../wide/item00003",root/"rename"/"sym")
putattr(root/"attrs"/"attr","org.example.bulk",b"b"*32768)
dropattr(root/"attrs"/"drop","org.example.bulk")
os.chmod(root/"attrs"/"permissions",0o600)
subprocess.run(["/bin/chmod","+a","everyone allow read",str(acl)],check=True)
with open(str(root/"attrs"/"resource")+"/..namedfork/rsrc","r+b") as f:
    f.seek(24576)
    f.write(b"s"*4096)
(root/"wide"/"item00001").unlink()
(root/"wide"/"item00002").write_bytes(b"abcd")
(off/"replacement").write_bytes(b"efgh")
os.replace(off/"replacement",root/"wide"/"item00003")
(root/"wide"/"added").write_bytes(b"added")
with split.open("r+b",buffering=0) as f:
    m=mmap.mmap(f.fileno(),0,access=mmap.ACCESS_WRITE,trackfd=False)
m[89123]^=255
b=snapshot()
m.close()
x,y=[pins[s["SnapshotUUID"]][1]/str(split.absolute()).lstrip("/") for s in (a,b)]
assert x.read_bytes()[89123]!=y.read_bytes()[89123]
print("CHALLENGE wide=8192 moved=1 exchanged=2 boundary=2 detached=1")
pair(name,a,b)
