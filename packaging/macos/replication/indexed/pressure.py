# The 25 live mappings cross three freezes. No zero/base stream and no oracle.
import ctypes as c, fcntl, struct
source=Path.cwd()
lib=libc
root=source/"src"
suffix="/..namedfork/rsrc"
def fork(p):
    return Path(str(p)+suffix)
def clone(p,q):
    assert lib.clonefile(os.fsencode(p),os.fsencode(q),0)==0,c.get_errno()
def mapped(p):
    with p.open("r+b",buffering=0) as f:
        return mmap.mmap(f.fileno(),0,access=mmap.ACCESS_WRITE,trackfd=False)
def xattr(p,name,value):
    assert lib.setxattr(os.fsencode(p),name,value,c.c_size_t(len(value)),0,0)==0,c.get_errno()
def punch(p,start,length):
    with p.open("r+b",buffering=0) as f:
        fcntl.fcntl(f,99,struct.pack("=IIqq",0,0,start,length))
def shrink(p,n):
    with p.open("r+b",buffering=0) as f:
        f.truncate(n)
        f.truncate(131072)
def writeat(p,off,data):
    with p.open("r+b",buffering=0) as f:
        assert os.pwrite(f.fileno(),data,off)==len(data)
def take(label):
    print("FREEZE",label,flush=True)
    return snapshot()

root.mkdir()
pattern=bytes(range(256))*512
for side in ("left","right","third"):
    (root/side).mkdir()
base=root/"base"
base.write_bytes(pattern)
owner=root/"fork"
owner.write_bytes(b"base")
fork(owner).write_bytes(pattern)
held={}
for i,n in enumerate([0,1,4095,4096,4097,16383,16384,16385,65535,65536,65537,131071]):
    p=root/"left"/str(i)
    clone(base,p)
    writeat(p,0,bytes([i+1]))
    os.link(p,root/"right"/str(i))
    q=root/"third"/str(i)
    clone(owner,q)
    writeat(fork(q),i+70,b"X")
    os.link(q,root/("fork-peer-"+str(i)))
    for name,obj in (("data",p),("fork",fork(q))):
        held[name,i]=mapped(obj)
for i in range(12):
    clone(base,root/("end-"+str(i)))
    clone(owner,root/("rend-"+str(i)))
for i in range(6):
    clone(base,root/("sparse-"+str(i)))
for i in range(4):
    (root/("attr-"+str(i))).write_bytes(b"attr")
    xattr(root/("attr-"+str(i)),b"org.restic.stress",pattern[:[1,3790,3803,65536][i]])
(root/"meta").write_bytes(b"M")
(root/"moved").mkdir()
(root/"moved"/"payload").write_bytes(pattern)
os.symlink("../base",root/"moved"/"sym")
(root/"zero").write_bytes(b"")
(root/"link-out").write_bytes(pattern)
os.link(root/"link-out",source/"external")
held["outside",0]=mapped(source/"external")
db=sqlite3.connect(root/"db")
assert db.execute("pragma journal_mode=wal").fetchone()[0]=="wal"
db.execute("pragma wal_autocheckpoint=0")
db.execute("create table t(k)")
db.commit()
# A long-lived mapping dirties the same page on both sides of successive snapshots.
for region in held.values():
    region[17001]^=1
    region.flush()
for i in range(32):
    q=root/f"untouched-{i}"
    q.mkdir()
    for j in range(32):
        (q/str(j)).write_bytes(bytes([i,j]))
a=take("A")
for step in (1,2):
    for (name,i),region in held.items():
        region[17001]^=step+1
        off=[0,1,4095,4096,4097,16383,16384,16385,65535,65536,65537,131071][i]
        region[off]^=17+step
        if i%3==0:region.flush()
    for i,n in enumerate([0,1,4095,4096,4097,16383,16384,16385,65535,65536,65537,131071]):
        for p in (root/("end-"+str(i)),fork(root/("rend-"+str(i)))):
            if step==1:shrink(p,n)
            else:
                writeat(p,n,b"W"*min(4097,131072-n))
                writeat(p,131071,b"!")
    for i in range(6):
        p=root/("sparse-"+str(i))
        off=[0,4096,12288,16384,65536,126976][i]
        if step==1:punch(p,off,4096)
        else:writeat(p,off+17,b"S")
    for i in range(4):
        size=([65536,3803,3790,1] if step==1 else [1,3790,3803,65536])[i]
        xattr(root/("attr-"+str(i)),b"org.restic.stress",bytes([step])*size)
    os.chmod(root/"meta",0o640 if step==1 else 0o600)
    os.chflags(root/"meta",0x8000 if step==1 else 0)
    db.execute("insert into t values(?)",(step,))
    db.commit()
    if step==1:
        (root/"moved").rename(root/"rename")
        (root/"left").rename(root/"swapped")
        (root/"right"/"1").unlink()
        clone(base,root/"right"/"1")
        (root/"zero").write_bytes(bytes(4096))
        clone(root/"swapped"/"2",root/"snapshot-child")
        b=take("B")
    else:
        (root/"rename").rename(root/"moved")
        (root/"swapped").rename(root/"left")
        os.link(root/"left"/"1",root/"new-alias")
        (root/"zero").write_bytes(b"")
        writeat(root/"snapshot-child",3,b"split")
        d=take("C")
for region in held.values():region.close()
db.close()

prev=a
assert len(created)==len(pins)==3
for left,right in ((a,b),(b,d)):
    def view(s):
        return pins[s["SnapshotUUID"]][1]/root.relative_to(volume)
    for i in range(12):
        old="left" if left is a else "swapped"
        new="swapped" if left is a else "left"
        assert (view(left)/old/str(i)).read_bytes()!=(view(right)/new/str(i)).read_bytes()
        assert fork(view(left)/"third"/str(i)).read_bytes()!=fork(view(right)/"third"/str(i)).read_bytes()
    assert (view(left)/"link-out").read_bytes()!=(view(right)/"link-out").read_bytes()
    print("REAL_MAPPED_CHANGES data=12 forks=12 outside=1",flush=True)
