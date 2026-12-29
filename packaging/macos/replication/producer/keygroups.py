"""Challenge the wire model with distinct equal-prefix DIR_RECs during live changes."""
from pathlib import Path
import os
assert os.environ["RUNNER_ENVIRONMENT"]=="github-hosted"
assert os.environ["GITHUB_REF"]=="refs/heads/test/apfs-replication-coverage-20261227"
exec((Path(__file__).parent/"model.py").read_text())
s=p.read_text()
def edit(a,b):
    global s
    assert s.count(a)==1,(a,s.count(a))
    s=s.replace(a,b)
s=s[:s.index("z=take(")]+r'''import random
z=take("Z")
root.mkdir()
# Apple's j_drec_hashed_key_t, lowercase ASCII, fixed width. Use only
# observed *serialized* length-and-hash matches as evidence.
crc_fn=c.CDLL(str(Path(os.environ["RUNNER_TEMP"])/"crc.dylib")).update32c
crc_fn.argtypes=[c.c_uint32,c.c_char_p,c.c_size_t]
crc_fn.restype=c.c_uint32
rng=random.Random(9178)
prefix={}
pairs=[]
for i in range(150000):
    name="p%016x"%rng.getrandbits(64)
    raw=name.encode("utf-32le")
    key=crc_fn(0xffffffff,raw,len(raw))&0x3fffff
    if key not in prefix:prefix[key]=name
    elif prefix[key] is not None and name!=prefix[key]:
        pairs.append((prefix[key],name))
        prefix[key]=None
        if len(pairs)==128:break
assert len(pairs)==128
del prefix
pool=root/"pairs"
pool.mkdir()
donor=root/"large"
donor.write_bytes(hashlib.shake_256(b"base").digest(6<<20))
clone(donor,root/"pinned-clone")
for i,(x,y) in enumerate(pairs):
    (pool/x).write_bytes(bytes([i])*16384)
    (pool/y).write_bytes(bytes([i+128])*8193)
    if i%4==0:os.link(pool/x,root/("alias%d"%i))
    if i%4==1:fork(pool/y).write_bytes(bytes([i])*16384)
case=root/"CASE"
case.write_bytes(b"upper")
sensitive=not (root/"case").exists()
print("CASE_SENSITIVE",sensitive)
if sensitive:(root/"case").write_bytes(b"lower")
a=take("A")
for i,(x,y) in enumerate(pairs):
    left,right=pool/x,pool/y
    if i%4==0:
        left.unlink()
        right.rename(left)
    if i%4==1:
        left.unlink()
        clone(right,left)
        writeat(fork(right),4095,b"new")
    if i%4==2:
        temp=pool/"temp"
        left.rename(temp)
        right.rename(left)
        temp.rename(right)
    if i%4==3:
        right.unlink()
        os.link(left,right)
donor.write_bytes(hashlib.shake_256(b"B").digest(6<<20))
if sensitive:case.rename(root/"case")
b=take("B")
for i,(x,y) in enumerate(pairs):
    left,right=pool/x,pool/y
    if i%4==0:
        os.link(root/("alias%d"%i),right)
    else:
        left.unlink()
        writeat(right,8191,b"Z")
(pool/"temp").write_bytes(b"new")
pool.rename(root/"moved")
donor.write_bytes(hashlib.shake_256(b"C").digest(6<<20))
d=take("C")
turns=0
def churn():
    # Mutate *live* names between successive producer reads. Never pass these
    # operations to the snapshot model and never mutate the pinned endpoints.
    global turns
    turns+=1
    offset=turns*4096%(5<<20)
    writeat(donor,offset,struct.pack("<Q",turns))
    child=root/"after-C"
    if child.exists():child.unlink()
    clone(donor,child)
    x,y=pairs[turns%len(pairs)]
    path=root/"moved"/y
    path.unlink()
    path.write_bytes(struct.pack("<Q",turns))
''' + s[s.index("os.chdir(lab)",s.index("z=take(")):]
edit("consumer(memoryview(buf).cast(\"B\")[:got.value])","consumer(memoryview(buf).cast(\"B\")[:got.value])\n                churn()")
edit("buf = c.create_string_buffer(4<<20)","buf = c.create_string_buffer(2<<20)")
edit("    return dec\n","""    groups=collections.defaultdict(set)
    for kind,parent,key,value in dec.catalog:
        if kind==9:
            groups[parent,key[:4]].add(key[4:])
    double=sum(len(v)>=2 for v in groups.values())
    print("DIR_GROUPS",label,double,"churn",turns)
    if label=="ZA":
        keys={key[4:-1]:u32(key,0) for kind,parent,key,value in dec.catalog if kind==9 and value is not None}
        direct=sum(keys[x.encode()]==keys[y.encode()] for x,y in pairs)
        print("PAIR_MATCH",direct)
        sample=pairs[0][0]
        for tail in (0,4):
            raw=sample.encode("utf-32le")+bytes(tail)
            print("HASH_SAMPLE","tail",tail,"wire",keys[sample.encode()]>>10,"expected",crc_fn(0xffffffff,raw,len(raw))&0x3fffff)
        assert direct==128
    return dec
""")
edit('print("MODEL_SEALED"', '''models["ZB"]=Catalog().update("ZB")
models["ZC"]=Catalog().update("ZC")
assert turns>12
print("MODEL_SEALED"''')
edit('print("COMPOSITION",len(check(models["BC"],models["AC"])))','''for x,y in [("BC","AC"),("BC","ZC"),("AB","ZB")]:
    failures=check(models[x],models[y])
    print("COMPOSITION",x,y,len(failures))
    if failures:bad.append((x,y))''')
p.write_text(s)
