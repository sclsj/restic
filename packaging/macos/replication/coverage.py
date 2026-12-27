"""Extra mutation families for the four-endpoint APFS test. Executed by native_matrix.py."""
import collections
import errno
import fcntl
import mmap
import stat
import struct
assert os.getenv("GITHUB_ACTIONS")=="true" and os.getenv("RESTIC_EPHEMERAL_MAC")=="1" and os.geteuid()==0
root=Path("src")
root.mkdir()
fsuffix="/..namedfork/rsrc"
rf="com.apple.ResourceFork"
base=b"A"*65536
native=("aio-write","lio-listio","pwritev","clonefileat","fclonefileat","renameatx-swap","fcopyfile-data","fcopyfile-all","persist","transfer")
fdops=("old-alias","mapped-alias","fd-unlink","link-to-replaced","fd-after-move","fork-alias","fork-swap","symlink-old-target")
forkops=("fork-fset","fork-set","fork-pwrite","fork-shrink","fork-regrow","fork-punch","fork-detached","fork-data-pair","fork-xattr-delete")
cases={}
skips=set()
def check(rc):
    if rc<0:
        e=ctypes.get_errno()
        raise OSError(e,os.strerror(e))
def xwrite(p,key,value,pos=0,fd=False):
    args=(os.fsencode(key),value,ctypes.c_size_t(len(value)),ctypes.c_uint32(pos),0)
    if fd:
        with p.open("r+b") as f: check(libc.fsetxattr(f.fileno(),*args))
    else:check(libc.setxattr(os.fsencode(p),*args))
def xdrop(p,key,fd=False):
    if fd:
        with p.open("r+b") as f: check(libc.fremovexattr(f.fileno(),os.fsencode(key),0))
    else:check(libc.removexattr(os.fsencode(p),os.fsencode(key),0))
def fork(p):
    return Path(str(p)+fsuffix)
def item(name):
    d=root/name
    d.mkdir()
    p=d/"data"
    p.write_bytes(base)
    cases[name]=p
    return p
for k in native:
    p=item(k)
    q=p.with_name("source")
    q.write_bytes(b"N"*65536)
    if k=="fcopyfile-all":xwrite(q,"org.example.control",b"source")
for k in forkops:
    p=item(k)
    fork(p).write_bytes(b"F"*131072)
for k in fdops:
    p=item(k)
    if k.startswith("fork-"):fork(p).write_bytes(b"R"*131072)
    if k=="symlink-old-target":os.symlink("data",p.with_name("via"))
    if k!="fd-after-move":os.link(p,p.with_name("surviving"))
    if k=="fork-swap":
        peer=p.with_name("peer")
        peer.write_bytes(b"B"*65536)
        fork(peer).write_bytes(b"Q"*131072)
def path_for(n,p):
    return p.with_name("surviving") if n in fdops and n!="fd-after-move" else p
# The max embedded size is a format limit, not an allocation oracle.
attrs={}
for prefix,key in (("short","org.example.x"),("long","org.example."+"a"*108),("resource",rf)):
    for n in (1,3803,3804,3805,4096,65536):
        for via in ("fd","path"):
            name=f"threshold-{prefix}-{n}-{via}"
            p=item(name)
            xwrite(p,key,b"A"*n)
            attrs[name]=(p,key,n,via=="fd")
for k in ("atomic-dirs","tree-clone","reparent","acl-inherit","acl-revoke","directory-xattr","link-outside","nanosecond","mmap-private","mmap-dual","mapped-punch","link-after-delete","mtime-restore","fchflags","far-sparse","openat-create","rename-noreplace","hardlink-metadata"):
    p=item(k)
    if k in ("atomic-dirs","tree-clone","reparent","acl-inherit"):
        for i in ("left","right"):
            d=p.with_name(i)
            d.mkdir()
            (d/"inner").write_bytes(i.encode())
    if k=="acl-revoke":subprocess.run(["/bin/chmod","+a","everyone allow read",p],check=True)
    if k=="hardlink-metadata":os.link(p,p.with_name("second"))
    if k=="link-outside":os.link(p,"external")
for j in range(32):
    d=root/f"quiet-{j}"
    d.mkdir()
    for i in range(8):(d/f"name{i}").write_bytes(b"still")
def pinned(s,path):
    return pins[s["SnapshotUUID"]][1]/str(path.absolute()).lstrip("/")
def snapshot_state(s,name):
    d=pinned(s,root/name)
    ret={}
    for p in [d]+sorted(d.rglob("*")):
        st=p.lstat()
        values={}
        for key in (rf,"org.example.control","org.example.tree","org.example.note",attrs[name][1] if name in attrs else "org.example.x"):
            size=libc.getxattr(os.fsencode(p),os.fsencode(key),None,0,0,1)
            if size<0:
                assert ctypes.get_errno() in (getattr(errno,"ENOATTR",93),errno.ENOTSUP,errno.EPERM,errno.EINVAL,errno.EISDIR),ctypes.get_errno()
                continue
            buf=ctypes.create_string_buffer(size)
            assert libc.getxattr(os.fsencode(p),os.fsencode(key),buf,ctypes.c_size_t(size),0,1)==size
            values[key]=hashlib.sha256(buf.raw).hexdigest()
        rel=str(p.relative_to(d))
        data=hashlib.sha256(p.read_bytes()).hexdigest() if stat.S_ISREG(st.st_mode) else os.readlink(p) if p.is_symlink() else ""
        acl=tuple(subprocess.check_output(["/bin/ls","-led",p],text=True).splitlines()[1:]) if name.startswith("acl-") else ()
        ret[rel]=(data,values,(st.st_mode,st.st_ino,st.st_uid,st.st_gid,st.st_nlink,st.st_size,st.st_mtime_ns,st.st_ctime_ns,st.st_flags,acl),st.st_blocks)
    return ret
def observe(x,y,phase):
    counts=collections.Counter()
    for name in sorted(cases):
        a0,b0=snapshot_state(x,name),snapshot_state(y,name)
        shared=a0.keys()&b0.keys()
        kinds=[]
        if a0.keys()!=b0.keys():kinds.append("name")
        for i,k in enumerate(("data","xattr","stat","blocks")):
            if any(a0[q][i]!=b0[q][i] for q in shared):kinds.append(k)
        silent=any(a0[q][:2]!=b0[q][:2] and a0[q][2]==b0[q][2] for q in shared)
        status="unsupported" if name in skips else "changed" if kinds else "same"
        counts[status]+=1
        counts["stat_silent"]+=int(silent)
        print("EFFECT",phase,name,status,"+".join(kinds) or "none","silent" if silent else "-")
    print("OBSERVED",phase,len(cases),dict(counts),flush=True)
    if phase in ("AB","BC"):assert counts["changed"]>=40,counts
hold=[]
def mapped(p,pos=16387,private=False):
    with p.open("r+b",buffering=0) as f:
        m=mmap.mmap(f.fileno(),0,access=mmap.ACCESS_COPY if private else mmap.ACCESS_WRITE,trackfd=False)
    m[pos]^=255
    hold.append(m)
def optional(k,exc):
    if exc.errno not in (errno.EINVAL,errno.ENOTSUP,errno.ENOSYS,errno.ENOTTY):raise exc
    skips.add(k)
    print("UNSUPPORTED",k,exc.errno)
a=snapshot()
for k in native:
    ret=subprocess.run([runner/"darwin-io",k],cwd=root/k,timeout=30)
    if ret.returncode==77:
        skips.add(k)
        print("UNSUPPORTED",k,77)
    else:ret.check_returncode()
for k,(p,key,n,fd) in attrs.items():
    xwrite(p,key,b"B"*(65536 if n<=3804 else 3803),fd=fd)
for k in forkops:
    p=cases[k]
    try:
        if k in ("fork-set","fork-fset"):xwrite(p,rf,b"P"*35,16381,k=="fork-fset")
        elif k=="fork-xattr-delete":xdrop(p,rf,True)
        elif k in ("fork-detached","fork-data-pair"):
            mapped(fork(p),65537)
            if k=="fork-data-pair":mapped(p)
        else:
            with fork(p).open("r+b",buffering=0) as f:
                if k=="fork-pwrite":assert os.pwrite(f.fileno(),b"cross",4095)==5
                if k in ("fork-shrink","fork-regrow"):os.ftruncate(f.fileno(),4097)
                if k=="fork-regrow":os.ftruncate(f.fileno(),131072)
                if k=="fork-punch":fcntl.fcntl(f.fileno(),99,struct.pack("=IIqq",0,0,16384,16384))
    except OSError as e:optional(k,e)
for k in fdops:
    p=cases[k]
    path=fork(p) if k.startswith("fork-") else p.with_name("via") if k=="symlink-old-target" else p
    with path.open("r+b",buffering=0) as f:
        if k=="fd-after-move":p.rename(p.with_name("moved"))
        elif k=="fork-swap":check(libc.renamex_np(os.fsencode(p),os.fsencode(p.with_name("peer")),2))
        elif k in ("fd-unlink","link-to-replaced"):p.unlink()
        else:
            q=p.with_name("temp")
            q.write_bytes(b"replacement")
            q.replace(p)
        if k=="link-to-replaced":os.link(p.with_name("surviving"),p.with_name("back"))
        if k in ("mapped-alias","fork-alias","fork-swap"):
            m=mmap.mmap(f.fileno(),0,access=mmap.ACCESS_WRITE,trackfd=False)
        else:assert os.pwrite(f.fileno(),b"old-fd",8190)==6
    if k in ("mapped-alias","fork-alias","fork-swap"):
        m[4100]^=255
        hold.append(m)
p=cases["atomic-dirs"]
with (p.with_name("left")/"inner").open("r+b") as f:
    check(libc.renamex_np(os.fsencode(p.with_name("left")),os.fsencode(p.with_name("right")),2))
    assert os.pwrite(f.fileno(),b"held",0)==4
p=cases["tree-clone"]
try:check(libc.clonefile(os.fsencode(p.with_name("left")),os.fsencode(p.with_name("copy")),0))
except OSError as e:optional("tree-clone",e)
p=cases["reparent"]
p.with_name("left").rename(p.with_name("right")/"nested")
p=cases["acl-inherit"].with_name("left")
subprocess.run(["/bin/chmod","+a","everyone allow read,readattr,file_inherit,directory_inherit",str(p)],check=True)
(p/"new").write_bytes(b"inherit")
subprocess.run(["/bin/chmod","-N",cases["acl-revoke"]],check=True)
xwrite(cases["directory-xattr"].parent,"org.example.tree",b"new"*6000)
Path("external").write_bytes(b"outside")
p=cases["nanosecond"]
os.utime(p,ns=(p.stat().st_atime_ns,p.stat().st_mtime_ns+1))
mapped(cases["mmap-private"],private=True)
mapped(cases["mmap-dual"],1)
mapped(cases["mmap-dual"],32769)
p=cases["mapped-punch"]
mapped(p,32777)
with p.open("r+b") as f:fcntl.fcntl(f,99,struct.pack("=IIqq",0,0,4096,4096))
p=cases["link-after-delete"]
os.link(p,p.with_name("q"))
p.unlink()
p=cases["mtime-restore"]
old=p.stat()
os.truncate(p,0)
p.write_bytes(b"Z"*65536)
os.utime(p,ns=(old.st_atime_ns,old.st_mtime_ns))
with cases["fchflags"].open("rb") as f:check(libc.fchflags(f.fileno(),0x8000))
with cases["far-sparse"].open("r+b") as f:assert os.pwrite(f.fileno(),b"x",8*1024*1024+1)==1
dirfd=os.open(cases["openat-create"].parent,os.O_RDONLY)
fd=os.open("child",os.O_WRONLY|os.O_CREAT|os.O_EXCL,0o640,dir_fd=dirfd)
os.close(fd)
os.close(dirfd)
p=cases["rename-noreplace"]
check(libc.renamex_np(os.fsencode(p),os.fsencode(p.with_name("final")),4))
xwrite(cases["hardlink-metadata"].with_name("second"),"org.example.note",b"shared")
b=snapshot()
observe(a,b,"AB")
for m in hold:m.close()
hold.clear()
for k,(p,key,n,fd) in attrs.items():
    xdrop(p,key,fd=fd)
    xwrite(p,key,b"C"*n,fd=not fd)
for k in ("fork-alias","fork-swap","fork-detached","fork-regrow","fork-data-pair"):
    mapped(fork(path_for(k,cases[k])),2065)
for k in ("old-alias","fd-unlink","link-to-replaced","fd-after-move","mapped-alias","symlink-old-target","hardlink-metadata"):
    p=cases[k]
    mapped(p.with_name("moved") if k=="fd-after-move" else path_for(k,p))
if "tree-clone" not in skips:mapped(cases["tree-clone"].with_name("copy")/"inner",0)
mapped(cases["reparent"].with_name("right")/"nested"/"inner",1)
mapped(cases["atomic-dirs"].with_name("right")/"inner",1)
c=snapshot()
observe(b,c,"BC")
for m in hold:m.close()
hold.clear()
d=snapshot()
observe(c,d,"CD")
env={"MATRIX_MOUNTS":str(mounts)}
for label,s in zip("ABCD",(a,b,c,d)):
    env[label+"_NAME"]=s["SnapshotName"]
    env[label+"_UUID"]=s["SnapshotUUID"]
invoke("TestShadowChain","chain",**env)
