# Executed in the pinned, guarded ASR harness, only on disposable ARM64 VMs.
import mmap, sqlite3, stat, hashlib
def measure(label,fn):
    return fn()
assert os.getenv("GITHUB_REPOSITORY")=="sclsj/restic"
assert os.getenv("GITHUB_REF")=="refs/heads/test/apfs-replication-coverage-20261227"
os.chdir(source)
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
        fcntl.fcntl(f,int(os.environ["PUNCH_CMD"]),struct.pack("=IIqq",0,0,start,length))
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
z=take("Z")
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
os.chdir(lab)
sys.argv=["verify",root,root,"asr"]
scope={}
exec((profiles/"verify_mutations.py").read_text().split("expected=manifest(a)")[0],scope)
manifest,check=scope["manifest"],scope["check"]
snaps=dict(Z=z,A=a,B=b,C=d)
views={}
for label in "ABC":
    m=pin(source,snaps[label],"src"+label)
    views[label]=m
frozen={k:manifest(v/"src") for k,v in views.items()}
def decode(label):
    dec=Decoder(save=True)
    stream(*[snaps[k] for k in label],dec.feed)
    assert dec.done and not dec.tail
    print("WIRE",label,"bytes",dec.n,"ops",sorted(dec.counts.items()),"kinds",sorted(dec.keys.items()),"fork_links",len(dec.forks),"streams",len(dec.ranges),"unsupported",sorted(dec.flags))
    return dec
seed=decode("ZA")
def apply(left,right,dec):
    data_owners,fork_owners=left
    ids=dict(data_owners)
    ids.update(dec.owner_stream)
    forks={k:v for k,v in fork_owners.items() if k not in dec.drop_forks}
    forks.update(dec.forks)
    return ids,forks
initial=apply(({},{}),None,seed)
def table(view):
    out={}
    for p in (view/"src").rglob("*"):
        st=p.lstat()
        if stat.S_ISREG(st.st_mode):out[st.st_ino]=p
    return out
def analyze(label,prior):
    prev,cur=label
    dec=decode(label)
    now=apply(prior,None,dec)
    native_ids=native(snaps[prev],snaps[cur])
    old,new=[table(views[k]) for k in label]
    diffs=check(frozen[prev],frozen[cur])
    print("FIELDS",label,len(diffs),dict(collections.Counter(f for v in diffs.values() for f in v)))
    totals=collections.Counter()
    problems=[]
    for ino,p in new.items():
        rel=str(p.relative_to(views[cur]/"src"))
        q=old.get(ino)
        def get(p,f):
            if p is None:return b""
            if f:
                if "com.apple.ResourceFork" not in scope["xattrs"](p):return b""
                return fork(p).read_bytes()
            return p.read_bytes()
        for f,kind in enumerate(("data","fork")):
            before,after=get(q,f),get(p,f)
            if before==after:continue
            totals[kind]+=1
            if q is not None:
                x,y=q.stat(),p.stat()
                same=(x.st_size,x.st_mtime_ns,x.st_ctime_ns)==(y.st_size,y.st_mtime_ns,y.st_ctime_ns)
                if same and native_ids is not None and ino not in native_ids:totals["silent_"+kind]+=1
            sid=now[f].get(ino)
            if sid is None and not f:sid=ino
            if not sid:
                totals["unresolved_"+kind]+=1
                problems.append((rel,kind,"unresolved",ino in dec.ids))
                continue
            if ino not in dec.ids:totals["without_owner_key_"+kind]+=1
            if ino not in dec.ids and sid not in dec.ranges and sid not in dec.ids:
                totals["no_signal_"+kind]+=1
                problems.append((rel,kind,"absent",sid,ino))
            # Controlled byte oracle with known target EOF. A new stream
            # can inherit clone data, so report missing reconstruction separately.
            patch=bytearray(before[:len(after)])
            patch.extend(bytes(len(after)-len(patch)))
            for op,off,n in dec.ranges.get(sid,[]):
                if off>=len(after):continue
                length=min(n,len(after)-off)
                patch[off:off+length]=dec.payload[sid,off][:length] if op==9 else bytes(length)
            if patch!=after:
                totals["patch_bad_"+kind]+=1
                problems.append((rel,kind,"patch",len(before),len(after),prior[f].get(ino),sid,ino in dec.ids,dec.ranges.get(sid,[])[:3]))
            else:totals["patched_"+kind]+=1
    print("WITNESS",label,json.dumps(totals,sort_keys=True))
    for item in problems[:32]:print("QUESTION",label,item)
    assert totals["data"]>=10 and totals["fork"]>=10
    return now,problems,dec.flags
at_b,problem1,flags1=analyze("AB",initial)
at_c,problem2,flags2=analyze("BC",at_b)
direct,problem3,flags3=analyze("AC",initial)
for m in views.values():run("/sbin/umount",m)
errors=[]
target_id=None
for label,previous in (("A",None),("B","A"),("C","B")):
    dst=transfer(label,snaps[label],snaps.get(previous))
    if target_id is None:target_id=info(dst)["VolumeUUID"]
    assert info(dst)["VolumeUUID"]==target_id
    for key in "ABC"[:"ABC".index(label)+1]:
        m=pin(dst,snaps[key],"replica"+label+key)
        diff=check(frozen[key],manifest(m/"src"))
        print("RECEIVER",label,key,"entries",len(frozen[key]),"mismatches",len(diff),"sample",list(diff.items())[:10])
        if diff:errors.append((label,key,len(diff)))
        run("/sbin/umount",m)
for key in "ABC":
    m=pin(source,snaps[key],"recheck"+key)
    assert manifest(m/"src")==frozen[key]
    run("/sbin/umount",m)
print("ENDPOINTS_STABLE","ABC","receiver_errors",errors,"wire_questions",list(map(len,(problem1,problem2,problem3))))
assert not errors
assert not (flags1|flags2|flags3|seed.flags),"unhandled record"
assert not (problem1 or problem2 or problem3),"review replay divergence"
print("CONTRAST_OK")
