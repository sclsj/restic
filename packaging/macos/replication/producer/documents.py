"""Disposable APFS document-ID, flags, unlinked descriptors and swap experiment."""
from pathlib import Path
import os
assert os.environ["RUNNER_ENVIRONMENT"]=="github-hosted"
assert os.environ["GITHUB_REF"]=="refs/heads/test/apfs-replication-coverage-20261227"
exec(Path(__file__).with_name("model.py").read_text())
s=p.read_text()
s=s[:s.index("pattern=bytes(")]+Path(__file__).with_name("documents_fixture.py").read_text()+"\n"+s[s.index("os.chdir(lab)",s.index("pattern=bytes(")):]
def edit(old,new):
    global s
    assert s.count(old)==1,(old,s.count(old))
    s=s.replace(old,new)
edit("def decode(label):","wire_docs={}\ndef decode(label):")
edit("self.catalog=[]","self.catalog=[]\n        self.docs=[]")
edit("            if op not in (2,5,6,7,8,9,10,12):",'''            if op==2:self.docs.append(struct.unpack_from("<IBIQ",buf,pos+1))
            if op not in (2,5,6,7,8,9,10,12):''')
edit("    return dec\n","""    wire_docs[label]=list(dec.docs)
    counted=collections.Counter()
    for kind,oid,key,v in dec.catalog:
        if kind!=4 or v is None:continue
        n=struct.unpack_from("<H",key)[0]
        flags,stored=struct.unpack_from("<HH",v)
        external=bool(flags&1)
        counted[len(key)+8,len(v),flags,stored,n==len(key)-2,key[-1]==0,external and len(v)>=12 and struct.unpack_from("<Q",v,4)[0]!=0]+=1
    print("ATTR_SHAPES",label,sorted(counted.items())[:64])
    print("DOC_OPERATIONS",label,len(dec.docs),dec.docs[:24])
    return dec
""")
edit('print("MODEL_SEALED"', '''models["ZB"]=Catalog().update("ZB")
models["ZC"]=Catalog().update("ZC")
print("MODEL_SEALED"''')
edit("bad=[]",'''bad=[]
observed={k:{doc:ino for _,ino,doc,flags in documents(v/"src") if doc} for k,v in views.items()}
observed["Z"]={}
for pair,records in wire_docs.items():
    state=dict(observed[pair[0]])
    for size,deleted,doc,ino in records:
        assert size==18 and deleted in (0,1) and doc>0
        assert bool(deleted)==(ino==0)
        if deleted:state.pop(doc,None)
        else:state[doc]=ino
    print("DOC_REPLAY",pair,len(state),state==observed[pair[1]])
    if state!=observed[pair[1]]:bad.append(("doc",pair))
for key,v in views.items():
    print("FROZEN_DOCS",key,documents(v/"src"))
    for name in ("no-dump","excluded"):
        assert (v/"src"/name).read_bytes()=={"A":b"seed","B":b"B","C":b"C"}[key]
''')
edit('print("COMPOSITION",len(check(models["BC"],models["AC"])))','''for x,y in (("BC","AC"),("BC","ZC"),("AB","ZB")):
    diff=check(models[x],models[y])
    print("COMPOSITION",x,y,len(diff))
    if diff:bad.append((x,y))
''')
p.write_text(s)
