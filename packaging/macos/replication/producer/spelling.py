"""Use the pinned wire receiver. Never pass a source manifest to it."""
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
edit("buf = c.create_string_buffer(4<<20)","buf = c.create_string_buffer(read_capacity)")
edit("if kind in (3,4,9):","if kind in (3,4,5,9,12):")
edit("dec=decode(label)",'''dec=decode(label)
        siblings={}
        back={}
        for kind,ino,key,value in dec.catalog:
            if value is not None and kind==5:
                assert len(key)==8 and len(value)>=10
                siblings[u64(key,0)]=(ino,u64(value,0),string(value[10:],u16(value,8)))
            if value is not None and kind==12:
                assert len(value)>=8
                back[ino]=u64(value,0)''')
edit("        children=collections.defaultdict(dict)",'''        mismatches=[(k,v) for k,v in siblings.items()
            if self.names.get((v[1],v[2]))!=v[0] or back.get(k,v[0])!=v[0]]
        print("SIBLINGS",label,len(siblings),len(back),"paired",len(back.keys()&siblings.keys()),"disagree",len(mismatches),repr(mismatches[:2]))
        if mismatches:sibling_issues.append(label)
        children=collections.defaultdict(dict)''')
s=s[:s.index("z=take(")]+r'''import unicodedata
read_capacity=4<<20
z=take("Z")
root.mkdir()
plain=root/"payload"
seed=hashlib.shake_256(b"repeatable hosted source").digest(6*1024*1024+4097)
plain.write_bytes(seed)
donor=root/"donor"
donor.write_bytes(seed[::-1])
clone(donor,root/"inheritor")
os.link(plain,root/"primary")
pairs=[("Alpha","ALPHA"),("caf\u00e9","cafe\u0301"),("A\u030a","\u00c5"),("\uac00","\u1100\u1161"),("\u00f6","\u006f\u0308")]
for i,(x,y) in enumerate(pairs):
    for direction in ("direct","via"):
        parent=root/(direction+str(i))
        parent.mkdir()
        (parent/x).mkdir()
        os.link(plain,parent/x/x)
        os.symlink("../../payload",parent/x/"symlink")
        os.link(plain,parent/"other")
region=mapped(plain)
region[17]^=1
region.flush()
a=take("A")
aview=pin(source,a,"earlyA")
def anchor(v):
    # This observation is independent of the receiver and never passed to it.
    return hashlib.sha256((v/"src"/"payload").read_bytes()).hexdigest()
before=anchor(aview)
def move(old,new,via):
    if via:
        tmp=old.with_name("transient")
        old.rename(tmp)
        tmp.rename(new)
    else:old.rename(new)
for step in (1,2):
    for i,(x,y) in enumerate(pairs):
        if step==2:x,y=y,x
        for direction in ("direct","via"):
            parent=root/(direction+str(i))
            move(parent/x/x,parent/x/y,direction=="via")
            move(parent/x,parent/y,direction=="via")
            if step==2:
                (parent/"other").unlink()
                os.link(root/"inheritor",parent/"other")
    # Keep the same mapping with closed file descriptor across all endpoints.
    for j in range(1,7):
        pos=j*(1<<20)
        region[pos-1:pos+2]=bytes([j,step,33])
    region[17]^=step+1
    if step==1:
        clone(donor,root/"survivor")
        donor.unlink()
        writeat(root/"inheritor",4194303,b"xy")
        writeat(root/"survivor",4095,b"abcd")
        b=take("B")
        bview=pin(source,b,"earlyB")
        mid=anchor(bview)
    else:
        clone(root/"inheritor",root/"grandchild")
        (root/"survivor").unlink()
        writeat(root/"grandchild",1048577,b"changed")
        d=take("C")
region.close()
assert before!=mid
print("FROZEN_PRE_STREAM",before==anchor(aview),mid==anchor(bview))
assert before==anchor(aview) and mid==anchor(bview)
''' + s[s.index("os.chdir(lab)",s.index("z=take(")):]
edit('m=pin(source,snaps[label],"src"+label)','m={"A":aview,"B":bview}.get(label) or pin(source,snaps[label],"src"+label)')
ver=m/"profiles/verify_mutations.py"
v=ver.read_text()
needle='unicodedata.normalize("NFC",str(p.relative_to(root)))'
assert v.count(needle)==1
ver.write_text(v.replace(needle,'str(p.relative_to(root))'))
start=s.index('base=Catalog()')
end=s.index('print("MODEL_SEALED"',start)
s=s[:start]+'''sibling_issues=[]
models={}
for capacity in (4,2,8):
    print("DRAIN_MIB",capacity)
    read_capacity=capacity<<20
    base=Catalog()
    prefix=str(capacity)+":"
    models[prefix+"ZA"]=base.update("ZA")
    chain=copy.deepcopy(base)
    models[prefix+"AB"]=chain.update("AB")
    models[prefix+"BC"]=chain.update("BC")
    models[prefix+"AC"]=base.update("AC")
    models[prefix+"ZB"]=Catalog().update("ZB")
    models[prefix+"ZC"]=Catalog().update("ZC")
    del base,chain
''' +s[end:]
edit('bad=[]', '''print("FROZEN_POST_STREAM",before==anchor(aview),mid==anchor(bview))
assert before==anchor(aview) and mid==anchor(bview) and mid!=anchor(views["C"])
for left,right in ("AB","BC"):
    lost=frozen[left].keys()-frozen[right].keys()
    gained=frozen[right].keys()-frozen[left].keys()
    print("RAW_NAMES",left+right,len(lost),len(gained),"equivalent",sum(unicodedata.normalize("NFC",k).casefold() in {unicodedata.normalize("NFC",n).casefold() for n in gained} for k in lost))
    assert lost and gained
bad=[]''')
edit('print("COMPOSITION",len(check(models["BC"],models["AC"])))','''for cap in ("4:","2:","8:"):
    for x,y in [("BC","AC"),("BC","ZC"),("AB","ZB")]:
        failures=check(models[cap+x],models[cap+y])
        print("COMPOSITION",cap,x,y,len(failures))
        if failures:bad.append((cap,x,y))
print("SIBLING_ISSUES",sibling_issues)
assert not sibling_issues''')
p.write_text(s)
