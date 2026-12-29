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
src=src.replace('assert row.pop("acl",None) in (None,"")','if row.get("acl"):print("ACL_PRESENT",row["mode"])')
src=src.replace('class Catalog:', '''def wire_acl(raw):
    if raw is None:return None
    assert len(raw)>=44
    endian=">" if struct.unpack_from(">I",raw)[0]==0x012cc16d else "<"
    assert struct.unpack_from(endian+"I",raw)[0]==0x012cc16d,(len(raw),raw[:4].hex())
    n=struct.unpack_from(endian+"I",raw,36)[0]
    assert 0<n<=128 and len(raw)==44+24*n,(len(raw),n)
    fn=lib.acl_copy_int if endian==">" else lib.acl_copy_int_native
    fn.argtypes=[c.c_void_p]
    fn.restype=c.c_void_p
    lib.acl_to_text.argtypes=[c.c_void_p,c.c_void_p]
    lib.acl_to_text.restype=c.c_void_p
    lib.acl_free.argtypes=[c.c_void_p]
    lib.acl_free.restype=c.c_int
    acl=fn(c.create_string_buffer(raw))
    assert acl
    try:
        ptr=lib.acl_to_text(c.c_void_p(acl),None)
        assert ptr
        try:
            value=c.string_at(ptr).decode()
            print("ACL_DECODED",len(raw),n,endian,digest(value.encode()))
            return value
        finally:lib.acl_free(c.c_void_p(ptr))
    finally:lib.acl_free(c.c_void_p(acl))
class Catalog:''')
src=src.replace('row=dict(type=stat.S_IFMT(mode)', 'row=dict(acl=wire_acl(attrs.pop("com.apple.system.Security",None)),type=stat.S_IFMT(mode)')
src=src.replace('for k in ("content","size"', 'for k in ("acl","content","size"')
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
