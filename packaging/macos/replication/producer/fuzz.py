"""Exercise the wire-only model on the pinned original mutation matrix."""
from pathlib import Path
import os
assert os.environ["RUNNER_ENVIRONMENT"]=="github-hosted" and os.environ["GITHUB_REF"]=="refs/heads/test/apfs-replication-coverage-20261227"
exec((Path(__file__).parent/"model.py").read_text())
src=p.read_text()
start=src.index('root.mkdir()')
end=src.index('os.chdir(lab)',start)
src=src[:start]+'''class NoSampling:
    def region_query(self,*args):return 0
    use_maximum=writable_fds=regions=region_query
pairs=[]
mutations.run("mutation-fuzz-9127",snapshot,lambda *args:pairs.append(args),NoSampling(),lab)
_,a,b=pairs[0]
'''+src[end:]
src=src.replace('snaps=dict(Z=z,A=a,B=b,C=d)','snaps=dict(Z=z,A=a,B=b)').replace('for label in "ABC":','for label in "AB":')
src=src.replace('else:raise ValueError(mode)','elif not stat.S_ISFIFO(mode):raise ValueError(mode)')
src=src.replace('return os.fsdecode(key[:-1])','return __import__("unicodedata").normalize("NFC",os.fsdecode(key[:-1]))')
src=src.replace('models["BC"]=chain.update("BC")','').replace('models["AC"]=base.update("AC")','models["ZB"]=Catalog().update("ZB")').replace('check(models["BC"],models["AC"])','check(models["AB"],models["ZB"])')
src=src.replace('assert row.pop("acl",None) in (None,"")','''if row.pop("acl",None):print("SOURCE_ACL",row["mode"])''')
src=src.replace('list(diff.items())[:6]','list(diff.items())[:30]')
src=src.replace('print("CATALOG_OK")','print("MUTATION_CATALOG_OK")')
src=src.replace('    diff=check(expected,actual)','''    diff=check(expected,actual)
    for k in ("content","size","presence","target","link","mode","xattrs","mtime","birth","flags"):
        names=[p for p,v in diff.items() if k in v]
        print("BY_FIELD",label,k,len(names),names[:6])
    if label=="AB":
        aview,bview=views["A"]/"src",views["B"]/"src"
        ids=native(snaps["A"],snaps["B"])
        assert ids is not None
        names=[]
        for k,left in frozen["A"].items():
            right=expected.get(k,{})
            if "content" not in left or "content" not in right or left["content"]==right["content"]:continue
            old,new=(aview/k).lstat(),(bview/k).lstat()
            def sig(s):return (s.st_ino,s.st_size,s.st_mtime_ns,s.st_ctime_ns)
            if sig(old)==sig(new) and new.st_ino not in ids:names.append(k)
        print("NATIVE_SILENT",len(names),"stale",sum(actual.get(n,{}).get("content")!=expected[n]["content"] for n in names))
        assert len(names)>=26''')
p.write_text(src)
