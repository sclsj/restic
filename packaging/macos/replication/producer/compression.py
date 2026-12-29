"""Probe the boundary between stored APFS streams and logical compressed files."""
from pathlib import Path
import os
assert os.environ["RUNNER_ENVIRONMENT"]=="github-hosted" and os.environ["GITHUB_REF"]=="refs/heads/test/apfs-replication-coverage-20261227"
exec((Path(__file__).parent/"model.py").read_text())
src=p.read_text()
start=src.index('pattern=bytes(')
end=src.index('os.chdir(lab)',start)
src=src[:start]+'''def compressed(p):
    return bool(p.stat().st_flags & 0x20)
def make(name,kind,step):
    temp=lab/("plain-"+name+"-"+str(step))
    if kind==0:payload=bytes([65+step])*2048
    elif kind==1:payload=bytes(range(251))*3500+bytes([step])
    else:
        block=b"".join(hashlib.sha256(str(i).encode()).digest() for i in range(512))
        payload=(block*4)*12+bytes([step])
    temp.write_bytes(payload)
    dest=root/name
    assert not dest.exists()
    run("/usr/bin/ditto","--hfsCompression",temp,dest)
    assert dest.read_bytes()==payload
    print("COMPRESSED_INPUT",name,kind,step,len(payload),compressed(dest))
    return dest
for kind in range(3):
    p=make("keep"+str(kind),kind,0)
    q=make("change"+str(kind),kind,0)
    clone(p,root/("clone"+str(kind)))
    os.link(q,root/("alias"+str(kind)))
    make("expand"+str(kind),kind,0)
    make("replace"+str(kind),kind,0)
(root/"ordinary").write_bytes(b"before")
a=take("A")
for kind in range(3):
    writeat(root/("alias"+str(kind)),500,b"mutation")
    p=root/("expand"+str(kind))
    if compressed(p):
        olddigest=hashlib.sha256(p.read_bytes()).digest()
        if Path("/usr/bin/afscexpand").exists():
            run("/usr/bin/afscexpand",p)
        else:
            writeat(p,0,p.read_bytes()[:1])
        assert hashlib.sha256(p.read_bytes()).digest()==olddigest
        print("EXPANSION",kind,compressed(p))
    (root/("replace"+str(kind))).unlink()
    make("replace"+str(kind),kind,1)
    os.chmod(root/("keep"+str(kind)),0o640)
(root/"ordinary").write_bytes(b"after")
b=take("B")
for kind in range(3):
    writeat(root/("clone"+str(kind)),150,b"after")
    make("incoming"+str(kind),kind,2)
d=take("C")
'''+src[end:]
src=src.replace('class Catalog:', '''questions={}
marked={}
logical_rows={}
native_decoder=c.CDLL(str(Path(os.environ["RUNNER_TEMP"])/"decode.dylib")).unpack_lzfse
native_decoder.argtypes=[c.c_void_p,c.c_size_t,c.c_void_p,c.c_size_t]
native_decoder.restype=c.c_size_t
def logical_bytes(info,store):
    assert len(info)==16 and info[:4]==b"fpmc" and u32(info,4)==8
    size=u64(info,8)
    assert 0<size<=16<<20
    count=(size+65535)//65536
    table=struct.unpack_from("<"+"I"*(count+1),store)
    assert table[0]==4*(count+1) and table[-1]==len(store),(table[0],table[-1],len(store))
    output=bytearray()
    for left,right in zip(table,table[1:]):
        assert 0<right-left<=65537 and right<=len(store)
        part=store[left:right]
        need=min(65536,size-len(output))
        if part[0]==6:
            assert len(part)==need+1
            output.extend(part[1:])
        else:
            frame=b"bvxn"+struct.pack("<II",need,len(part))+part+b"bvx$"
            buf=c.create_string_buffer(need+1)
            got=native_decoder(buf,need+1,frame,len(frame))
            assert got==need,(need,got)
            output.extend(buf.raw[:got])
    assert len(output)==size
    return bytes(output)
class Catalog:''')
src=src.replace('        oldnodes=self.nodes.copy()', '''        oldnodes=self.nodes.copy()
        questions[label]={}
        logical_rows[label]={}
        marked[label]=dec.ids|set(dec.ranges)|dec.key_ids|set(dec.owner_stream.values())''')
src=src.replace('                if ino not in oldnodes', '''                if "com.apple.decmpfs" in attrs or flags & 0x20:
                    raw=attrs.get("com.apple.decmpfs",b"")
                    assert len(raw)>=16
                    tag,codec,logical=struct.unpack_from("<IIQ",raw)
                    decoded=logical_bytes(raw,attrs["com.apple.ResourceFork"])
                    logical_rows[label][rel]=(len(decoded),digest(decoded))
                    questions[label][rel]=(ino,sid,size,codec,logical,len(raw),len(attrs.get("com.apple.ResourceFork",b"")))
                if ino not in oldnodes''')
src=src[:src.index("bad=[]")]+'''unexpected=[]
mismatch=0
for label,actual in models.items():
    expected=frozen[label[-1]]
    normalize(expected);normalize(actual)
    diff=check(expected,actual)
    recognized=questions[label]
    print("RAW_BOUNDARY",label,"total",len(actual),"compressed",len(recognized),"mismatch",len(diff),"fields",dict(collections.Counter(f for fields in diff.values() for f in fields)))
    for rel,(ino,sid,size,codec,logical,stored,rsrc) in recognized.items():
        print("REPRESENTATION",label,rel,"codec",codec,"logical",logical,"wire_eof",size,"inline_record",stored,"rsrc_bytes",rsrc,"changed_id",ino in marked[label],"raw_diff",diff.get(rel,[]))
        assert expected[rel]["size"]==logical and expected[rel]["flags"]&0x20
    projected=copy.deepcopy(actual)
    for rel,(length,checksum) in logical_rows[label].items():
        projected[rel]["content"]=checksum
        projected[rel]["size"]=length
        for internal in ("com.apple.decmpfs","com.apple.ResourceFork"):
            del projected[rel]["xattrs"][internal]
    corrected=check(expected,projected)
    print("LOGICAL_BOUNDARY",label,"decoded",len(logical_rows[label]),"differences",len(corrected),list(corrected.items())[:4])
    if corrected:unexpected.append((label,"corrected",len(corrected)))
    for rel,fields in diff.items():
        if rel not in recognized or set(fields)-{"xattrs","content","size"}:
            unexpected.append((label,rel,fields))
        if "content" in fields:mismatch+=1
    if label[0] in frozen:
        changes=check(frozen[label[0]],expected)
        absent=[]
        for rel,fields in changes.items():
            if "content" not in fields and "presence" not in fields and "flags" not in fields:continue
            path=views[label[-1]]/"src"/rel
            if path.exists() and path.lstat().st_ino not in marked[label] and path.parent.stat().st_ino not in marked[label]:
                absent.append(rel)
        print("CANDIDATES",label,len(changes),"unexplained",absent)
        if absent:unexpected.append((label,"unexplained",absent))
for m in views.values():run("/sbin/umount",m)
print("LIMIT",mismatch,"raw byte differences","unexpected",unexpected[:8])
assert not unexpected
if not questions["ZA"]:raise SystemExit("compression unavailable, no confirmation")
assert mismatch>0
print("COMPRESSION_BOUNDARY_CONFIRMED")
'''
p.write_text(src)
