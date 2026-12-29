"""Audit ordinary-seed stream associations against the independent wire receiver."""
import os, sys
from pathlib import Path
assert os.environ["RUNNER_ENVIRONMENT"]=="github-hosted"
assert os.environ["GITHUB_REF"]=="refs/heads/test/apfs-replication-coverage-20261227"
fixture=sys.argv[1]
assert fixture in ("model","compression","fuzz")
print("OBSERVE_FIXTURE",fixture)
probe=Path("../internal/apfs/generation_probe_darwin.go").read_text().split("/*",1)[1].split("*/",1)[0]
assert "static gen_sample sample_owner(" in probe
# Compile the exact C sampler the ordinary seed uses, with a small FFI adapter.
probe+="""
void owner_check(const char *path, uint64_t *out) {
    uint64_t sid=0;
    gen_sample s=sample_owner(path,&sid);
    out[0]=s.device;out[1]=s.inode;out[2]=sid;out[3]=s.generation;
}
uint64_t recursive_check(const char *path) {return directory_generation(path);}
"""
(Path(os.environ["RUNNER_TEMP"])/"observer.c").write_text(probe)
exec(Path(__file__).with_name(fixture+".py").read_text())
body=p.read_text()
def insert(old,new):
    global body
    assert body.count(old)==1,(old,body.count(old))
    body=body.replace(old,new)
insert("class Catalog:", "wire_bindings={}\nclass Catalog:")
insert("        dec=decode(label)", """        dec=decode(label)
        wire_bindings[label]={}""")
insert("            result[rel]=row","""            result[rel]=row
            if stat.S_ISREG(mode):
                assert rel not in wire_bindings[label]
                wire_bindings[label][rel]=(ino,sid)""")
insert('def normalize(rows):',r'''# The models have already been sealed. None of the observations below
# are visible to stream decoding, catalog construction, or the archive planner.
probe=c.CDLL(str(Path(os.environ["RUNNER_TEMP"])/"observer.dylib"))
probe.owner_check.argtypes=[c.c_char_p,c.POINTER(c.c_uint64)]
probe.owner_check.restype=None
probe.recursive_check.argtypes=[c.c_char_p]
probe.recursive_check.restype=c.c_uint64
observations={}
for label,view in views.items():
    rows={}
    for name,row in frozen[label].items():
        if "content" not in row:continue
        path=view/"src"/name
        st=path.lstat()
        observed=(c.c_uint64*4)()
        probe.owner_check(os.fsencode(path),observed)
        device,ino,sid,gen=observed
        assert device==st.st_dev and ino==st.st_ino and sid!=0,(label,name,tuple(observed))
        rows[name]=(ino,sid)
    observations[label]=rows
errors=[]
for label,w in wire_bindings.items():
    o=observations[label[-1]]
    off=[n for n in w.keys()|o.keys() if w.get(n)!=o.get(n)]
    print("BINDINGS",label,"names",len(w),"observed",len(o),"different",len(off),
          "split_names",sum(i!=s for i,s in w.values()),"aliases",len(w)-len(set(w.values())),
          "shared_sids",len(set(w.values()))-len({s for i,s in w.values()}))
    if off:
        print("BINDING_DIFF",[(n,w.get(n),o.get(n)) for n in off[:5]])
        errors.append(label)
for label in wire_bindings:
    if label[0]=="Z":continue
    left,right=label
    old,new=observations[left],observations[right]
    common={n for n in old.keys()&new.keys() if old[n][0]==new[n][0]}
    changed={n for n in common if frozen[left][n]["content"]!=frozen[right][n]["content"]}
    prefixes=set()
    for n in changed:prefixes.update(Path(n).parents)
    comparable=nonzero=same=0
    for rel in prefixes:
        x,y=(views[k]/"src"/rel for k in label)
        if x.lstat().st_ino!=y.lstat().st_ino:continue
        comparable+=1
        a0,b0=(probe.recursive_check(os.fsencode(q)) for q in (x,y))
        if a0 and b0:
            nonzero+=1
            if a0==b0:same+=1
    print("MIGRATION",label,"common",len(common),"different_sid",sum(old[n]!=new[n] for n in common),
          "same_identity_changed_bytes",len(changed),"ancestors",comparable,"nonzero_pairs",nonzero,"equal_nonzero",same)
assert not errors,errors
print("BINDINGS_OK")
def normalize(rows):''')
p.write_text(body)
