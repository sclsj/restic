"""Compare selected restored aliases and their ancestors against frozen B."""
import os,sys,stat,runpy,hashlib
from pathlib import Path
assert os.getenv("RESTIC_EPHEMERAL_MAC")=="1" and os.geteuid()==0 and __debug__
a,b=map(Path,sys.argv[1:3])
mode=sys.argv[3]
names=sys.argv[4:]
assert len(names)>=6 and len(set(names))==len(names)
darwin=runpy.run_path(os.environ["MATRIX_VERIFY"])
v={"__name__":"verifier"}
exec(Path(os.environ["MUTATION_VERIFIER"]).read_text().split("expected=manifest(a)")[0],v)
def state(p):
    st=p.lstat()
    return (st.st_mode,st.st_uid,st.st_gid,darwin["metadata"](p),v["xattrs"](p))
def inspect(root):
    aliases={}
    result={}
    for name in names:
        p=root/name
        s=p.lstat()
        assert stat.S_ISREG(s.st_mode) and s.st_size<=2<<20
        result[name]=(state(p),s.st_size,hashlib.sha256(p.read_bytes()).digest(),aliases.setdefault((s.st_dev,s.st_ino),name))
    assert len(aliases)<len(names)
    return result
assert inspect(a)==inspect(b)
print("SAMPLE_RESTORE",mode,len(names),"bytes=equal links=equal xattrs=equal ACL_flags_times=equal",flush=True)
