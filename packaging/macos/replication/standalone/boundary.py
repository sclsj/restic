# Swaps, replacements, document associations, and outside writers across three freezes.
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
def swap(x,y):
    assert lib.renamex_np(os.fsencode(x),os.fsencode(y),2)==0,c.get_errno()
for i in range(16):
    folder=root/f"quiet{i}"
    folder.mkdir()
    for j in range(32):(folder/f"item{j}").write_bytes(bytes([i,j]))
for d0 in ("one","two","outsider"):
    folder=(source if d0=="outsider" else root)/d0
    folder.mkdir()
    (folder/"same").write_bytes((d0.encode()*65536)[:131072])
    (folder/"nest").mkdir()
    (folder/"nest"/"same").write_bytes(d0.encode())
    os.link(folder/"same",folder/"nest"/"alias")
    os.symlink("../same",folder/"nest"/"target")
    xattr(folder,b"org.restic.change",d0.encode())
    fork(folder/"same").write_bytes(d0.encode()*32768)
excluded=source/"outsider"
os.link(root/"one"/"same",source/"outside-alias")
os.link(root/"two"/"same",root/"inside-alias")
active=mapped(source/"outside-alias")
active[111]^=11
active.flush()
(root/"no-dump").write_bytes(b"A")
os.chflags(root/"no-dump",1)
(root/"excluded").write_bytes(b"A")
xattr(root/"excluded",b"com.apple.metadata:com_apple_backup_excludeItem",plistlib.dumps("com.apple.backupd",fmt=plistlib.FMT_BINARY))
(root/"orphan").write_bytes(b"A"*65536)
old=mapped(root/"orphan")
old[123]^=1
old.flush()
def doc_id(p):
    req=struct.pack("=HHIIIII",5,0,0x80100000,0,0,0,0)
    buf=c.create_string_buffer(28)
    if lib.getattrlist(os.fsencode(p),req,buf,len(buf),0x21)!=0:return None
    n,mask,_,_,_,_,doc=struct.unpack("=7I",buf.raw)
    return doc if n==28 and mask&0x100000 else None
for i in range(3):
    q=root/f"doc{i}"
    q.write_bytes(bytes([i+5])*4096)
    os.chflags(q,0x40)
    assert doc_id(q)
extra=root/"untagged"
extra.mkdir()
plain=extra/"data"
plain.write_bytes(b"z"*131072)
os.link(plain,source/"plain-outside")
os.link(plain,root/"quiet2"/"plain-alias")
writer=mapped(source/"plain-outside")
writer[10]=7
writer.flush()
a=take("A")
writer[4095:4097]=b"12"
writer.flush()
swap(root/"doc0",root/"doc1")
os.chflags(root/"doc2",0)
swap(root/"one",root/"two")
swap(root/"one",excluded)
(root/"orphan").unlink()
old[123]^=2
old.flush()
clone(excluded/"same",root/"orphan")
(root/"no-dump").write_bytes(b"B")
(root/"excluded").write_bytes(b"B")
active[4095:4097]=b"AB"
active.flush()
writeat(fork(root/"two"/"same"),16383,b"visible fork update")
b=take("B")
old[123]^=3
old.flush()
old.close()
swap(excluded,root/"one")
swap(root/"two",root/"one")
writeat(root/"orphan",4095,b"C")
os.link(root/"orphan",root/"orphan-alias")
(root/"inside-alias").unlink()
os.link(root/"one"/"same",root/"inside-alias")
(root/"no-dump").write_bytes(b"C")
(root/"excluded").write_bytes(b"C")
active[4095:4097]=b"CD"
active.flush()
writer[4095:4097]=b"34"
writer.flush()
(root/"doc1").unlink()
d=take("C")
writer.close()
active.close()
def view(item):
    return pins[item["SnapshotUUID"]][1]/root.relative_to(volume)
for sn,letter in ((a,b"A"),(b,b"B"),(d,b"C")):
    assert (view(sn)/"excluded").read_bytes()==(view(sn)/"no-dump").read_bytes()==letter
assert (view(b)/"two"/"same").read_bytes()[4095:4097]==b"AB"
assert (view(d)/"one"/"same").read_bytes()[4095:4097]==b"CD"
assert not (view(b)/"orphan").samefile(view(b)/"inside-alias")
assert doc_id(view(a)/"doc0")==doc_id(view(b)/"doc0")!=0
assert (view(a)/"doc0").stat().st_ino==(view(b)/"doc1").stat().st_ino
assert not doc_id(view(b)/"doc2")
for s,expected in ((a,b"zz"),(b,b"12"),(d,b"34")):
    assert (view(s)/"quiet2"/"plain-alias").read_bytes()[4095:4097]==expected
print("BOUNDARY_EVIDENCE swaps=4 endpoints=3 outside_mapped=4 hints=2 tracked=3",flush=True)
prev=a
assert len(created)==len(pins)==3
