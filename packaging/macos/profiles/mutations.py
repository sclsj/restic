"""Separate synthetic inputs for Darwin data, namespace and metadata operations."""
import collections
import ctypes as c
import errno
import fcntl
import hashlib
import json
import mmap
import os
from pathlib import Path
import random
import shutil
import sqlite3
import stat
import struct
import subprocess
import sys
import time

lib=c.CDLL(None,use_errno=True)
payload=bytes(range(256))*256
newbytes=b"Z"*len(payload)

def checked(value):
    if value<0:
        e=c.get_errno()
        raise OSError(e,os.strerror(e))

def xwrite(p,name,data,flags=0,offset=0):
    checked(lib.setxattr(os.fsencode(p),name.encode(),data,len(data),offset,flags))

def setattrlist(p,bit,buf,via_fd=False):
    req=struct.pack("=HHIIIII",5,0,bit,0,0,0,0)
    if via_fd:
        with p.open("r+b") as f:
            checked(lib.fsetattrlist(f.fileno(),req,buf,len(buf),0))
    else:
        checked(lib.setattrlist(os.fsencode(p),req,buf,len(buf),1))

def run(scenario,snapshot,pair,probe,out):
    assert os.getenv("RESTIC_EPHEMERAL_MAC")=="1" and os.getenv("GITHUB_ACTIONS")=="true" and sys.platform=="darwin" and os.geteuid()==0
    src=Path("src")
    src.mkdir()
    cases={}
    def case(kind,label,setup=lambda p:None,optional=False):
        key=kind+"-"+label
        assert key not in cases
        d=src/key
        d.mkdir()
        p=d/"data"
        p.write_bytes(payload)
        try:setup(p)
        except OSError as e:
            if not optional:raise
            print("SKIP_SETUP",key,str(e),flush=True)
            return lambda fn:fn
        def add(fn):
            cases[key]=(kind,p,fn,optional)
            return fn
        return add

    def write(p,method,pos,n,ending):
        flags=os.O_RDWR
        if method=="append":flags|=os.O_APPEND
        if method=="sync":flags|=os.O_SYNC
        if method=="trunc":flags|=os.O_TRUNC
        if method=="stdio":
            with p.open("r+b") as stream:
                stream.seek(pos)
                assert stream.write(b"Z"*n)==n
                if ending=="sync":stream.flush();os.fsync(stream.fileno())
            return
        fd=os.open(p,flags)
        try:
            if method=="dup":
                other=os.dup(fd)
                os.close(fd)
                fd=other
            if method=="nocache":fcntl.fcntl(fd,48,1)
            os.lseek(fd,pos,0)
            if method=="pwrite":size=os.pwrite(fd,b"Z"*n,pos)
            elif method=="writev":size=os.writev(fd,[b"Y"*(n//2),b"Z"*(n-n//2)])
            else:size=os.write(fd,b"Z"*n)
            assert size==n
            if ending=="sync":os.fsync(fd)
            if ending=="fullsync":fcntl.fcntl(fd,51)
            if ending=="barrier":fcntl.fcntl(fd,85)
            if ending=="held":handles.append(fd);fd=None
        finally:
            if fd is not None:os.close(fd)

    handles=[]
    mappings={}
    readers=[]
    for method in ("write","pwrite","writev","stdio","dup","sync","nocache","trunc"):
        for label,pos,n in [("first",0,1),("cross-block",4095,3),("cross-page",16383,4),("middle",32768,128),("last",65535,1),("extend",65534,12),("hole",131072,1)]:
            case("io",method+"-"+label)(lambda p,m=method,x=pos,z=n:write(p,m,x,z,"close"))
    for method in ["write","pwrite","writev","append","trunc"]:
        for ending in ["sync","fullsync","barrier","held"]:
            case("flush",method+"-"+ending,optional=ending in ("barrier","fullsync"))(lambda p,m=method,e=ending:write(p,m,149,16,e))
    for api in ["path","fd"]:
        for size in [0,1,4095,4096,4097,16383,16384,32768,65535,65536,65537,262144]:
            def change(p,a=api,n=size):
                if a=="path":os.truncate(p,n)
                else:
                    with p.open("r+b") as f:os.ftruncate(f.fileno(),n)
            case("resize",f"{api}-{size}")(change)
    for start in [0,1,4096,16384,65535]:
        for refill in ["hole","data","restore"]:
            def regrow(p,pos=start,mode=refill):
                os.truncate(p,pos)
                os.truncate(p,len(payload))
                if mode!="hole":
                    with p.open("r+b") as f:
                        f.seek(pos)
                        f.write((newbytes if mode=="data" else payload)[pos:])
            case("regrow",f"{start}-{refill}")(regrow)
    for start,size in [(0,4096),(4096,4096),(16384,16384),(32768,32768),(0,65536)]:
        def punch(p,x=start,n=size):
            with p.open("r+b") as f:fcntl.fcntl(f,99,struct.pack("=IIqq",0,0,x,n))
        case("sparse",f"punch-{start}-{size}",optional=True)(punch)
    for flags in [2,4]:
        def prealloc(p,a=flags):
            with p.open("r+b") as f:fcntl.fcntl(f,42,struct.pack("=IIqqq",a,3,0,1<<20,0))
        case("sparse",f"preallocate-{flags}",optional=True)(prealloc)
    for hot in [False,True]:
        for keep in [False,True]:
            for ending in ["active","sync","async","unmap","readonly","reader","idle","private"]:
                for pos in [0,32769]:
                    key=f"{'hot' if hot else 'fresh'}-{'fd' if keep else 'detached'}-{ending}-{pos}"
                    def setup(p,h=hot,k=keep,e=ending):
                        fd=os.open(p,os.O_RDWR)
                        m=mmap.mmap(fd,0,access=mmap.ACCESS_COPY if e=="private" else mmap.ACCESS_WRITE,trackfd=False)
                        if k:handles.append(fd)
                        else:os.close(fd)
                        if h:m[:]=b"H"*len(m);m.flush()
                        if e=="reader":
                            with p.open("rb") as f:readers.append(mmap.mmap(f.fileno(),0,access=mmap.ACCESS_READ,trackfd=False))
                        mappings[p]=m
                    def change(p,e=ending,x=pos):
                        m=mappings[p]
                        if e=="idle":return
                        m[x:x+11]=b"Q"*11
                        if e=="sync":m.flush()
                        if e=="async":checked(lib.msync(c.c_void_p(c.addressof(c.c_char.from_buffer(m))),c.c_size_t(len(m)),1))
                        if e=="readonly":checked(lib.mprotect(c.c_void_p(c.addressof(c.c_char.from_buffer(m))),c.c_size_t(len(m)),mmap.PROT_READ))
                        if e in ("unmap","reader"):m.close()
                    case("map",key,setup)(change)
    for api in ["chmod","fchmod"]:
        for bits in [0o400,0o600,0o640,0o644,0o700,0o755,0o1755,0o2750,0o4755]:
            def mode(p,a=api,b=bits):
                if a=="chmod":os.chmod(p,b)
                else:
                    with p.open("rb") as f:os.fchmod(f.fileno(),b)
            case("perm",f"{api}-{bits:o}")(mode)
    for owner,group in [(1,-1),(-1,1),(1,1),(0,0)]:
        for fd in [False,True]:
            def chown(p,o=owner,g=group,k=fd):
                if k:
                    with p.open("rb") as f:os.fchown(f.fileno(),o,g)
                else:os.chown(p,o,g)
            case("owner",f"{owner}-{group}-{int(fd)}")(chown)
    for bit,label in [(0x200,"birth"),(0x400,"modified"),(0x800,"change"),(0x1000,"access"),(0x2000,"backup"),(0x10000000,"added"),(0x4000,"finder"),(0x8000,"owner"),(0x10000,"group"),(0x20000,"permissions"),(0x40000,"flags")]:
        val=struct.pack("=qq",1600000000,54321) if bit<=0x2000 or bit==0x10000000 else (b"TEXTttxt"+bytes(24) if bit==0x4000 else struct.pack("=I",{0x20000:0o640,0x40000:0x8000}.get(bit,1)))
        for via in [False,True]:
            case("attr",label+("-fd" if via else "-path"),optional=True)(lambda p,b=bit,v=val,f=via:setattrlist(p,b,v,f))
    for name,bits in [("hidden",0x8000),("nodump",1),("opaque",8),("archived",0x10000),("tracked",0x40)]:
        case("flags",name,optional=True)(lambda p,b=bits:os.chflags(p,b))
    for label,delta in [("minus", -10**9),("plus",10**9),("nano",1),("same",0)]:
        for fd in [False,True]:
            def times(p,d=delta,k=fd):
                s=p.stat()
                t=(s.st_atime_ns,s.st_mtime_ns+d)
                if k:
                    with p.open("rb") as f:os.utime(f.fileno(),ns=t)
                else:os.utime(p,ns=t)
            case("time",label+("-fd" if fd else "-path"))(times)
    for key in ["com.example.attr","com.apple.ResourceFork","com.apple.FinderInfo","com.apple.metadata:com_apple_backup_excludeItem","com.apple.metadata:_kMDItemUserTags"]:
        for action in ["add","replace","remove","recreate"]:
            def initial(p,a=action,k=key):
                if a!="add":xwrite(p,k,b"TEXTttxt"+bytes(24) if k.endswith("FinderInfo") else b"original")
            def update(p,a=action,k=key):
                if a in ("remove","recreate"):checked(lib.removexattr(os.fsencode(p),k.encode(),0))
                if a!="remove":xwrite(p,k,b"JPEGttxt"+bytes(24) if k.endswith("FinderInfo") else b"new-value",4 if a=="replace" else 2)
            case("xattr",key+"-"+action,initial,optional=key!="com.example.attr")(update)
    for n in (0,1,4095,4096,4097,65536):
        case("xattr","length-"+str(n),optional=True)(lambda p,z=n:xwrite(p,"com.example.bytes",b"X"*z))
    for flags in [1,2,4,8,15,1<<24,1<<25,8|(1<<27)]:
        def cp(p,f=flags):
            other=p.with_name("other")
            other.write_bytes(newbytes)
            os.chmod(other,0o644)
            xwrite(other,"com.example.attr",b"source")
            if f in (1<<24,1<<25):p.unlink()
            checked(lib.copyfile(os.fsencode(other),os.fsencode(p),None,f))
        case("copyfile",str(flags),optional=True)(cp)
    for label in ["replace","write-clone","write-base","truncate","xattr","chmod","append"]:
        def clone(p):
            checked(lib.clonefile(os.fsencode(p),os.fsencode(p.with_name("clone")),0))
        def editclone(p,k=label):
            q=p.with_name("clone")
            if k=="replace":q.replace(p)
            elif k=="truncate":os.truncate(q,4096)
            elif k=="xattr":xwrite(q,"com.example.attr",b"x")
            elif k=="chmod":q.chmod(0o444)
            elif k=="append":write(q,"append",0,10,"close")
            else:write(q if k=="write-clone" else p,"pwrite",42,32,"close")
        case("clone",label,clone)(editclone)
    for kind in ["symlink","hardlink"]:
        for label in ["add","drop","rename","replace","edit-alias","write-base","xattr","unlink-base","relink-base"]:
            def link(p,k=kind,a=label):
                d=p.parent/"sub"
                d.mkdir()
                if a!="add":
                    if k=="symlink":os.symlink("../data",d/"alias")
                    else:os.link(p,d/"alias")
            def editlink(p,k=kind,a=label):
                q=p.parent/"sub/alias"
                if a=="add":
                    if k=="symlink":os.symlink("../data",q)
                    else:os.link(p,q)
                elif a=="drop":q.unlink()
                elif a=="rename":q.rename(q.with_name("moved"))
                elif a=="replace":q.unlink();q.write_bytes(b"replaced")
                elif a=="xattr":xwrite(q,"com.example.attr",b"value",1)
                elif a=="unlink-base":p.unlink()
                elif a=="relink-base":p.unlink();p.write_bytes(newbytes)
                elif a=="edit-alias":q.write_bytes(newbytes)
                else:p.write_bytes(newbytes)
            case(kind,label,link,optional=label=="xattr")(editlink)
    for label in ["rename","case","unicode","newline","cross-dir","delete","atomic","recreate","exchange","swap","temp-roundtrip","file-dir","file-link","file-fifo","hidden","move-dir","mkdir","empty-dir","rename-dir","remove-dir","move-file-back"]:
        def initname(p):
            (p.parent/"sub").mkdir()
            (p.parent/"peer").write_bytes(newbytes)
        def modify(p,k=label):
            q=p.with_name("peer")
            d=p.parent/"sub"
            if k in ("rename","case","unicode","newline","hidden"):p.rename(p.with_name({"rename":"file","case":"DATA","unicode":"café-名字","newline":"two\nlines","hidden":".secret"}[k]))
            elif k=="cross-dir":p.rename(d/"file")
            elif k=="delete":p.unlink()
            elif k=="atomic":q.replace(p)
            elif k=="recreate":p.unlink();p.write_bytes(newbytes)
            elif k=="exchange":checked(lib.exchangedata(os.fsencode(p),os.fsencode(q),0))
            elif k=="swap":checked(lib.renamex_np(os.fsencode(p),os.fsencode(q),2))
            elif k=="temp-roundtrip":p.rename(d/"tmp");(d/"tmp").rename(p)
            elif k=="file-dir":p.unlink();p.mkdir();(p/"child").write_bytes(newbytes)
            elif k=="file-link":p.unlink();os.symlink("peer",p)
            elif k=="file-fifo":p.unlink();os.mkfifo(p)
            elif k=="move-dir":p.parent.rename(p.parent.with_name(p.parent.name+"-new"))
            elif k=="mkdir":(d/"child").mkdir();(d/"child"/"file").write_bytes(payload)
            elif k=="empty-dir":(d/"empty").mkdir()
            elif k=="rename-dir":d.rename(p.with_name("renamed"))
            elif k=="remove-dir":d.rmdir()
            elif k=="move-file-back":p.rename(d/"moved");(d/"moved").write_bytes(newbytes);(d/"moved").rename(p)
        case("name",label,initname,optional=label in ("exchange","swap"))(modify)
    for label in ("file","dir"):
        def acl(p,k=label):
            target=p if k=="file" else p.parent
            subprocess.run(["/bin/chmod","+a","everyone allow read,readattr",target],check=True)
        case("acl",label)(acl)
    for method in ["write","pwrite","writev","trunc","stdio","dup","sync"]:
        def backdate(p,m=method):
            s=p.stat()
            write(p,m,32768,32,"close")
            os.utime(p,ns=(s.st_atime_ns,s.st_mtime_ns))
        case("restored-mtime",method)(backdate)
    if scenario.startswith("mutation-fuzz"):
        rng=random.Random(int(scenario.split("-")[-1]))
        for j in range(384):
            op=[(rng.randrange(6),rng.randrange(65536),rng.randrange(1,64)) for _ in range(rng.randint(2,12))]
            def sequence(p,steps=op):
                st=p.stat()
                for k,x,n in steps:
                    if k==0:write(p,"write",x,n,"close")
                    elif k==1:os.truncate(p,x)
                    elif k==2:p.chmod(0o600|n)
                    elif k==3:os.utime(p,ns=(st.st_atime_ns,st.st_mtime_ns))
                    elif k==4:xwrite(p,"com.example.fuzz",str(x).encode())
                    else:
                        q=p.with_name("tmp")
                        q.write_bytes(hashlib.sha256(str(x).encode()).digest())
                        q.replace(p)
            case("random",str(j))(sequence)
    case("control","quiet")(lambda p:None)
    case("control","rewrite-same")(lambda p:p.write_bytes(payload))
    case("control","gap")(lambda p:None)
    sql=src/"sqlite"
    sql.mkdir()
    db=sqlite3.connect(sql/"db")
    assert db.execute("pragma journal_mode=wal").fetchone()[0]=="wal"
    db.execute("pragma wal_autocheckpoint=0")
    db.execute("create table t(k)")
    db.commit()
    def sample():
        probe.region_query(2)
        probe.use_maximum(3)
        found=set()
        for func in [probe.regions,probe.writable_fds]:
            ids=(c.c_uint64*16384)()
            n=func(c.c_uint32(src.stat().st_dev),ids,len(ids))
            assert n>=0,n
            found.update(ids[:n])
        return found
    a=snapshot()
    results={}
    for key,(kind,path,fn,optional) in cases.items():
        try:
            fn(path)
            results[key]="applied"
        except (OSError,AttributeError) as exc:
            if not optional:raise
            results[key]="unsupported "+str(exc)
            print("UNSUPPORTED",key,str(exc),flush=True)
    db.execute("insert into t values(71)")
    db.commit()
    ids=sample()
    with (src/"control-gap"/"data").open("r+b") as f:gap=mmap.mmap(f.fileno(),0,access=mmap.ACCESS_WRITE,trackfd=False)
    gap[:]=newbytes
    b=snapshot()
    gap.close()
    ids.update(sample())
    selected=[str(p.absolute()) for p in src.rglob("*") if stat.S_ISREG(p.lstat().st_mode) and p.lstat().st_ino in ids]
    os.environ["OBSERVED_PATHS"]=json.dumps(selected)
    (out/"cases.json").write_text(json.dumps(results,indent=2))
    print("COUNTS",len(results),"applied",list(results.values()).count("applied"),"sampled_paths",len(selected),collections.Counter(v[0] for v in cases.values()),flush=True)
    assert list(results.values()).count("applied")>=200
    try:
        pair(scenario,a,b)
    finally:
        for m in list(mappings.values())+readers:m.close()
        for fd in handles:os.close(fd)
        db.close()
