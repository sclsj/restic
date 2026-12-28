# Exact small-volume experiment. Catalog and bytes originate only in the wire.
import copy
def u16(data,off):return struct.unpack_from("<H",data,off)[0]
def u32(data,off):return struct.unpack_from("<I",data,off)[0]
def u64(data,off):return struct.unpack_from("<Q",data,off)[0]
def string(key,n):
    assert len(key)==n and key[-1]==0 and b"\0" not in key[:-1]
    return os.fsdecode(key[:-1])
def inode(value):
    assert len(value)>=92
    sid,mode=u64(value,8),u16(value,80)
    size=0
    if len(value)>92:
        n=u16(value,92)
        pos=96+4*n
        for j in range(n):
            typ=value[96+4*j]
            width=u16(value,98+4*j)
            assert pos+width<=len(value)
            if typ==8:
                assert width==40
                size=u64(value,pos)
            pos+=(width+7)&~7
    return (mode,sid,size,u32(value,72),u32(value,76),u32(value,68),u64(value,16),u64(value,24),u64(value,32),u64(value,40))
def digest(b):return hashlib.sha256(b).hexdigest()
class Catalog:
    def __init__(self):
        self.nodes={}
        self.names={}
        self.attrs={}
        self.blocks={}
    def update(self,label):
        dec=decode(label)
        assert not dec.flags
        oldnodes=self.nodes.copy()
        previous=collections.defaultdict(set)
        for ino,n in oldnodes.items():
            if stat.S_ISREG(n[0]):previous[n[1]].add(ino)
        for kind,ino,key,value in dec.catalog:
            if kind==3:
                if value is None:self.nodes.pop(ino,None)
                else:self.nodes[ino]=inode(value)
            elif kind==9:
                name=string(key[4:],u32(key,0)&1023)
                if value is None:self.names.pop((ino,name),None)
                else:self.names[ino,name]=u64(value,0)
            elif kind==4:
                name=string(key[2:],u16(key,0))
                if value is None:self.attrs.pop((ino,name),None)
                elif u16(value,0)&1:
                    assert len(value)>=52
                    self.attrs[ino,name]=(u64(value,4),u64(value,12))
                else:
                    assert len(value)==u16(value,2)+4
                    self.attrs[ino,name]=value[4:]
        # Bound deletion to the current buffer to avoid allocating for
        # delete-to-end records. The fixture includes no file above 16 MiB.
        for sid,rs in dec.ranges.items():
            dst=self.blocks.setdefault(sid,bytearray())
            for op,off,n in rs:
                if op==9:
                    assert off+n<=16<<20
                    if off+n>len(dst):dst.extend(bytes(off+n-len(dst)))
                    dst[off:off+n]=dec.payload[sid,off]
                elif op in (10,12):
                    if off<len(dst):
                        count=min(n,len(dst)-off)
                        dst[off:off+count]=bytes(count)
                else:raise ValueError(op)
        def data(sid,size):
            assert size<=16<<20
            return bytes(self.blocks.get(sid,b"")[:size]).ljust(size,b"\0")
        children=collections.defaultdict(dict)
        for (parent,name),ino in self.names.items():children[parent][name]=ino
        result={}
        seen=set()
        aliases={}
        def visit(ino,rel):
            assert ino in self.nodes,(label,rel,ino)
            mode,sid,size,uid,gid,flags,birth,mtime,ctime,atime=self.nodes[ino]
            attrs={}
            for (obj,name),v in self.attrs.items():
                if obj==ino:
                    attrs[name]=data(*v) if isinstance(v,tuple) else v
            target=attrs.pop("com.apple.fs.symlink",None)
            row=dict(type=stat.S_IFMT(mode),mode=stat.S_IMODE(mode),uid=uid,gid=gid,flags=flags,mtime=mtime,ctime=ctime,atime=atime,birth=birth,xattrs={k:digest(v) for k,v in attrs.items()})
            result[rel]=row
            if stat.S_ISREG(mode):
                row.update(link=aliases.setdefault(ino,rel),size=size,content=digest(data(sid,size)))
                if ino not in oldnodes and previous.get(sid):
                    emitted=sum(n for op,o,n in dec.ranges.get(sid,[]) if op==9)
                    print("INHERIT",label,rel,"ino",ino,"sid",sid,"older",sorted(previous[sid]),"size",size,"write_bytes",emitted)
            elif stat.S_ISLNK(mode):
                assert target is not None
                row["target"]=os.fsdecode(target.rstrip(b"\0"))
            elif stat.S_ISDIR(mode):
                assert ino not in seen
                seen.add(ino)
                for key,val in sorted(children[ino].items()):
                    visit(val,key if rel=="." else rel+"/"+key)
            else:raise ValueError(mode)
        visit(children[2]["src"],".")
        print("MODEL",label,"entries",len(result),"regular",sum("content" in v for v in result.values()),"forks",sum("com.apple.ResourceFork" in v["xattrs"] for v in result.values()),"links",sum(v.get("link",k)!=k for k,v in result.items()),"payload_store",sum(map(len,self.blocks.values())))
        return result
base=Catalog()
models={"ZA":base.update("ZA")}
chain=copy.deepcopy(base)
models["AB"]=chain.update("AB")
models["BC"]=chain.update("BC")
models["AC"]=base.update("AC")
print("MODEL_SEALED",len(models))
# Only now inspect the frozen files. Compare link partitions within the selection.
frozen={k:manifest(v/"src") for k,v in views.items()}
def normalize(rows):
    groups=collections.defaultdict(list)
    for name,r in rows.items():
        if "link" in r:groups[r["link"]].append(name)
    canon={k:min(v) for k,v in groups.items()}
    for row in rows.values():
        if "link" in row:row["link"]=canon[row["link"]]
        # ACL text is a separate OS rendering. No ACL mutation in this fixture.
        assert row.pop("acl",None) in (None,"")
bad=[]
for label,actual in models.items():
    expected=frozen[label[-1]]
    normalize(expected);normalize(actual)
    diff=check(expected,actual)
    print("CATALOG_DIFF",label,len(diff),dict(collections.Counter(f for fields in diff.values() for f in fields)))
    for name,fields in list(diff.items())[:6]:
        print("MISMATCH",label,name,fields,[(f,str(expected.get(name,{}).get(f))[:100],str(actual.get(name,{}).get(f))[:100]) for f in fields])
    if diff:bad.append(label)
for k,m in views.items():
    assert inventory(source)[snaps[k]["SnapshotUUID"].upper()]["SnapshotXID"]==snaps[k]["SnapshotXID"]
    run("/sbin/umount",m)
print("COMPOSITION",len(check(models["BC"],models["AC"])))
assert not bad,bad
print("CATALOG_OK")
