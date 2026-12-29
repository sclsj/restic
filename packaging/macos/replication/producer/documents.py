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
edit("self.catalog=[]","self.catalog=[]\n        self.docs=[]")
edit("            if op not in (2,5,6,7,8,9,10,12):",'''            if op==2:self.docs.append(struct.unpack_from("<BQQ",buf,pos+1))
            if op not in (2,5,6,7,8,9,10,12):''')
edit("    return dec\n","""    print("DOC_OPERATIONS",label,len(dec.docs),dec.docs[:24])
    return dec
""")
edit('print("MODEL_SEALED"', '''models["ZB"]=Catalog().update("ZB")
models["ZC"]=Catalog().update("ZC")
print("MODEL_SEALED"''')
edit("bad=[]",'''bad=[]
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
