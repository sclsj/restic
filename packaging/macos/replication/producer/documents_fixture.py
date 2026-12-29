# Only immutable A/B/C are compared. The old descriptors remain open.
def doc_id(p):
    req=struct.pack("=HHIIIII",5,0,0x80100000,0,0,0,0)
    buf=c.create_string_buffer(28)
    if lib.getattrlist(os.fsencode(p),req,buf,len(buf),0x21)!=0:return None
    n,mask,_,_,_,_,doc=struct.unpack("=7I",buf.raw)
    return doc if n==28 and mask&0x100000 else None
def swap(x,y):
    assert lib.renamex_np(os.fsencode(x),os.fsencode(y),2)==0,c.get_errno()
sizes=(1,3790,3803,65536)
for i,n in enumerate(sizes):
    q=root/f"attr-{i}"
    q.write_bytes(b"attr")
    xattr(q,b"org.restic.stress",b"A"*n)
def documents(base):
    return [(p.name,p.lstat().st_ino,doc_id(p),p.lstat().st_flags) for p in sorted(base.glob("doc*"))]
for sub in ("one","two"):
    (root/sub).mkdir()
    (root/sub/"same").write_bytes(sub.encode()*8192)
    os.link(root/sub/"same",root/(sub+"-alias"))
for i in range(6):
    f=root/f"doc{i}"
    f.write_bytes(bytes([i+1])*65536)
    os.chflags(f,0x40)
    doc_id(f)
(root/"no-dump").write_bytes(b"seed")
os.chflags(root/"no-dump",1)
(root/"excluded").write_bytes(b"seed")
xattr(root/"excluded",b"com.apple.metadata:com_apple_backup_excludeItem",__import__("plistlib").dumps("com.apple.backupd",fmt=__import__("plistlib").FMT_BINARY))
(root/"replaced").write_bytes(b"A"*65536)
old=mapped(root/"replaced")
old[100]^=1
old.flush()
print("LIVE_DOCS A",documents(root))
a=take("A")
for i,n in enumerate(reversed(sizes)):xattr(root/f"attr-{i}",b"org.restic.stress",b"B"*n)
swap(root/"one",root/"two")
swap(root/"doc0",root/"doc1")
(root/"doc2").rename(root/"doc2-moved")
(root/"doc3").unlink()
(root/"doc3").write_bytes(b"new")
(root/"temp").write_bytes(b"replacement")
os.replace(root/"temp",root/"doc4")
os.chflags(root/"doc5",0)
(root/"no-dump").write_bytes(b"B")
(root/"excluded").write_bytes(b"B")
(root/"replaced").unlink()
old[40001]^=2
old.flush()
clone(root/"one"/"same",root/"replaced")
print("LIVE_DOCS B",documents(root))
b=take("B")
old[39999]^=4
old.flush()
old.close()
for i,n in enumerate(sizes):xattr(root/f"attr-{i}",b"org.restic.stress",b"C"*n)
(root/"doc2-moved").rename(root/"doc2")
(root/"doc1").unlink()
(root/"doc3").rename(root/"doc1")
(root/"doc5").unlink()
(root/"no-dump").write_bytes(b"C")
(root/"excluded").write_bytes(b"C")
swap(root/"one",root/"two")
writeat(root/"replaced",123,b"after")
print("LIVE_DOCS C",documents(root))
d=take("C")
