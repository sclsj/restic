"""Compare restored data to the frozen endpoint, and preservation to the forced restore."""
import ctypes as c
import hashlib
import json
import os
from pathlib import Path
import shutil
import sqlite3
import stat
import subprocess
import sys
import tempfile
import unicodedata

assert os.getenv("RESTIC_EPHEMERAL_MAC")=="1" and os.getenv("GITHUB_ACTIONS")=="true" and sys.platform=="darwin" and os.geteuid()==0
lib=c.CDLL(None,use_errno=True)
a,b,mode=Path(sys.argv[1]),Path(sys.argv[2]),sys.argv[3]

def xattrs(p):
    path=os.fsencode(p)
    size=lib.listxattr(path,None,0,1)
    if size<0: raise OSError(c.get_errno(),"listxattr")
    if size==0:return {}
    names=c.create_string_buffer(size)
    assert lib.listxattr(path,names,size,1)==size
    result={}
    for k in names.raw.rstrip(b"\0").split(b"\0"):
        n=lib.getxattr(path,k,None,0,0,1)
        if n<0: raise OSError(c.get_errno(),"getxattr")
        buf=c.create_string_buffer(n)
        assert lib.getxattr(path,k,buf,n,0,1)==n
        result[os.fsdecode(k)]=hashlib.sha256(buf.raw).hexdigest()
    return result

def manifest(root):
    result={}
    names={}
    for p in sorted(root.rglob("*")):
        s=p.lstat()
        rel=unicodedata.normalize("NFC",str(p.relative_to(root)))
        assert rel not in result
        row={"type":stat.S_IFMT(s.st_mode),"mode":stat.S_IMODE(s.st_mode),"uid":s.st_uid,"gid":s.st_gid,"flags":s.st_flags,"mtime":s.st_mtime_ns,"xattrs":xattrs(p)}
        if stat.S_ISREG(s.st_mode):
            row.update(link=names.setdefault((s.st_dev,s.st_ino),rel),size=s.st_size,content=hashlib.sha256(p.read_bytes()).hexdigest())
        if stat.S_ISLNK(s.st_mode):row["target"]=os.readlink(p)
        if rel.startswith("acl-"):row["acl"]=subprocess.check_output(["/bin/ls","-led",p],text=True).splitlines()[1:]
        result[rel]=row
    return result

def check(l,r):
    errors={}
    for name in sorted(l.keys()|r.keys()):
        if name not in l or name not in r:errors[name]=["presence"]
        elif l[name]!=r[name]:errors[name]=sorted(k for k in l[name].keys()|r[name].keys() if l[name].get(k)!=r[name].get(k))
    return errors

expected=manifest(a)
got=manifest(b)
miss=check(expected,got)
bytes_bad={k:v for k,v in miss.items() if set(v)&{"presence","type","link","size","content","target"}}
evidence=Path(os.environ["RUNNER_TEMP"])/"native-results"
forced=evidence/"forced.json"
if mode=="forced":forced.write_text(json.dumps(got,sort_keys=True))
relative=check(json.loads(forced.read_text()),got)
(evidence/f"restore-{mode}.json").write_text(json.dumps({"frozen":miss,"versus_forced":relative},indent=2))
print("RESTORE",mode,"entries",len(got),"byte_or_link_diff",len(bytes_bad),"metadata_or_other_diff",len(miss),"versus_forced",len(relative),json.dumps(list(miss.items())[:12]),flush=True)
# Independent restores recreate symlinks at different times. Keep all raw differences in evidence and permit only that measured baseline limitation in the incremental comparison.
unexpected={p:v for p,v in relative.items() if not (v==["mtime"] and p in got and p in expected and got[p]["type"]==stat.S_IFLNK and "mtime" in miss.get(p,[]))}
print("PRESERVATION",mode,"unexpected_relative",len(unexpected),"symlink_time_only",len(relative)-len(unexpected),flush=True)
if mode in ("forced","native","walk","replication","combined","bootstrap","historical-bootstrap","native-events-writers","snapshot-diff","clone"):
    assert not bytes_bad and not unexpected,(bytes_bad,list(unexpected)[:10])
    sql_dir="sqlite" if (b/"sqlite"/"db").exists() else "sql"
    if (b/sql_dir/"db").exists():
        with tempfile.TemporaryDirectory() as d:
            for p in (b/sql_dir).glob("db*"):
                if p.name!="db-shm":shutil.copyfile(p,Path(d)/p.name)
            db=sqlite3.connect(Path(d)/"db")
            assert db.execute("pragma integrity_check").fetchall()==[("ok",)]
            assert db.execute("select k from t").fetchall()==[(n,) for n in json.loads(os.getenv("SQL_ROWS","[71]"))]
            db.close()

# This verifier runs only AFTER publication and restore. The planner receives
# neither the names nor the previous Time Machine comparison.
if os.getenv("NATIVE_PHASE")=="mutation-fuzz-9127":
    old=Path(os.environ["FROZEN_OLD"])
    def mapped(kinds):
        return {f"map-{age}-{fd}-{kind}-{off}/data" for age in ("fresh","hot")
                for fd in ("detached","fd") for kind in kinds for off in (0,32769)}
    silent=mapped(("active","reader","readonly"))|{"control-gap/data","sqlite/db-shm"}
    names=silent|mapped(("async","sync","unmap"))|{"name-atomic/data","name-swap/data",
        "name-swap/peer","random-195/data","random-224/data","sqlite/db-wal"}
    names.update(f"flush-{n}-held/data" for n in ("append","pwrite","write","writev"))
    names.update(f"restored-mtime-{n}/data" for n in ("dup","pwrite","stdio","sync","write","writev"))
    names.update(f"sparse-punch-{n}/data" for n in ("0-4096","0-65536","16384-16384","32768-32768","4096-4096"))
    assert len(names)==71 and len(silent)==26
    assert hashlib.sha256("\n".join(sorted(names)).encode()).hexdigest()=="be27169a3b362849445a86a49d329afa47f3d117a85d45b43b3e574002753997"
    unchanged=[n for n in names if (old/n).exists() and (old/n).read_bytes()==(a/n).read_bytes()]
    assert all((b/n).read_bytes()==(a/n).read_bytes() for n in names)
    print("WITNESSES",mode,"verified",len(names),"changed",len(names)-len(unchanged),"silent_changed",len(silent-set(unchanged)),"unchanged",unchanged)
    assert not unchanged
