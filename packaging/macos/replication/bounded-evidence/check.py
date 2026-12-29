"""Validate retained synthetic job excerpts. No macOS execution or stream input."""
from pathlib import Path
import re
base=Path(__file__).parent
def read(job):
    return (base/f"{job}.txt").read_text().splitlines()
def rows(lines,kind):
    return [l for l in lines if l.startswith(kind+" ")]
def field(line,name):
    return re.search(r"(?:^| )"+name+r"=(\S+)",line)[1]

for job in (162283535175,162283534875):
    l=read(job)
    assert l[-1]=="CATALOG_OK" and "SIBLING_ISSUES []" in l
    assert "FROZEN_PRE_STREAM True True" in l and "FROZEN_POST_STREAM True True" in l
    assert rows(l,"RAW_NAMES")==["RAW_NAMES AB 31 31 equivalent 30","RAW_NAMES BC 31 31 equivalent 30"]
    assert l.count("SIBLINGS AB 10 0 paired 0 disagree 0 []")==3
    assert {f"CATALOG_DIFF {b}:{d} 0 {{}}" for b in (2,4,8) for d in ("ZA","AB","BC","AC","ZB","ZC")}==set(rows(l,"CATALOG_DIFF"))
    assert len(rows(l,"COMPOSITION"))==9 and all(x.endswith(" 0") for x in rows(l,"COMPOSITION"))
for job in (162282774896,162289813412):
    scale,=rows(read(job),"SCALE")
    assert [int(field(scale,k)) for k in ["names","postings","flushes","size_B"]]==[9268755,9361443,1148,1605750784]
assert "RESIDENCY verify RssFile: 1569444 kB" in read(162289813412)
restores=0
for job in (162282774975,162282774981,162282775023,162282775069,162285687220,162285687258):
    l=read(job)
    pressure=job in (162282774975,162282775023)
    ranges=job in (162285687220,162285687258)
    steps=2 if pressure else 1
    modes=6 if ranges else 4
    assert len(rows(l,"PENDING"))==len(rows(l,"CHAIN"))==steps
    assert len(rows(l,"SEALED"))==steps+1
    for a,b in zip(rows(l,"PENDING"),rows(l,"CHAIN")):
        assert field(a,"tree")==field(b,"tree") and field(a,"fallback")=="false"
        assert field(a,"phase")==field(b,"phase") and int(field(b,"modes"))==modes
    assert len(rows(l,"DARWIN_METADATA_OK"))==len(rows(l,"RESTORE"))==steps*modes
    assert all("byte_or_link_diff 0 metadata_or_other_diff 0 versus_forced 0" in r for r in rows(l,"RESTORE"))
    restores+=steps*modes
    assert l[-1].startswith(f"ROLLING_VERIFIED steps={steps} restores={steps*modes} ")
    if pressure:
        assert all("native_stat_silent=8 direct_id=2 planned=8" in r for r in rows(l,"BLIND_AUDIT"))
        assert len(rows(l,"BLIND_AUDIT"))==2
    elif ranges:
        for mode,hashed in (("physical",0),("verified",227997704)):
            assert f"RANGES mode={mode} considered=7 unsupported=1 small_or_new=1 reused_B=227997704 hashed_B={hashed} rechunked_B=20565185" in l
    else:
        assert "BLIND_AUDIT phase=B native_stat_silent=26 direct_id=26 planned=26" in l
        assert len(rows(l,"WITNESSES"))==4 and all("verified 71 changed 71 silent_changed 26" in x for x in rows(l,"WITNESSES"))
        assert rows(l,"COUNTS")[0].startswith("COUNTS 723 applied 722 sampled_paths 0 ")
assert restores==36
print("PASS spelling=36 full_restores=36 scale=2")

for job in (162291736671,162291736974,162291736997,162291737086):
    l=read(job)
    assert l[-1]=="CATALOG_OK" and "PAIR_MATCH 128" in l
    assert f"CASE_SENSITIVE {job in (162291736671,162291736997)}" in l
    assert "HASH_SAMPLE tail 0 wire 2563001 expected 2563001" in l
    assert "HASH_SAMPLE tail 4 wire 2563001 expected 779724" in l
    assert len(rows(l,"DIR_GROUPS"))==6 and int(rows(l,"DIR_GROUPS")[-1].split()[-1])>12
    assert {f"CATALOG_DIFF {d} 0 {{}}" for d in ("ZA","AB","BC","AC","ZB","ZC")}==set(rows(l,"CATALOG_DIFF"))
    assert len(rows(l,"COMPOSITION"))==3 and all(x.endswith(" 0") for x in rows(l,"COMPOSITION"))
print("PASS keygroups=24")

def profile(job,total):
    l=read(job)
    root,=rows(l,"CHAIN")
    pending,=rows(l,"PENDING")
    seed,last=rows(l,"SEALED")
    assert field(root,"tree")==field(pending,"tree") and field(pending,"fallback")=="false"
    assert int(field(root,"files"))==total and field(root,"modes")=="4"
    assert int(field(rows(l,"INDEX_COMPLETE")[0],"seed_flushes"))>0
    assert {field(x,"mode") for x in rows(l,"CONTROL")}=={"forced","walk","native"}
    assert all(field(x,"tree")==field(root,"tree") for x in rows(l,"CONTROL"))
    assert {x.split()[1] for x in rows(l,"SAMPLE_RESTORE")}=={"forced","indexed","walk","native"}
    assert all(x.endswith("bytes=equal links=equal xattrs=equal ACL_flags_times=equal") for x in rows(l,"SAMPLE_RESTORE"))
    assert l[-1].startswith("ROLLING_VERIFIED steps=1 sample_restores=4 ")
    print("PASS profile",total)
profile(162287712129,10003)

owner_total=ancestor_total=endpoint_total=0
for job in (162404835825,162404836101,162404836110,162404836169,162404836183,162404836188):
    l=read(job)
    assert "BINDINGS_OK" in l
    variant=rows(l,"OBSERVE_FIXTURE")[0].split()[1]
    assert {"model":"CATALOG_OK","compression":"COMPRESSION_BOUNDARY_CONFIRMED","fuzz":"MUTATION_CATALOG_OK"}[variant]==l[-1]
    endpoints={}
    for r in rows(l,"BINDINGS"):
        parts=r.split()
        values=dict(zip(parts[2::2],map(int,parts[3::2])))
        assert values["names"]==values["observed"]>0 and values["different"]==0
        assert values["split_names"]>0 and values["aliases"]>0
        owner_total+=values["names"]
        end=parts[1][-1]
        assert endpoints.setdefault(end,values["names"])==values["names"]
    endpoint_total+=sum(endpoints.values())
    for r in rows(l,"MIGRATION"):
        parts=r.split()
        values=dict(zip(parts[2::2],map(int,parts[3::2])))
        assert values["nonzero_pairs"]==0
        ancestor_total+=values["ancestors"]
    if variant=="fuzz":
        assert "NATIVE_SILENT 26 stale 0" in l
    elif variant=="model":
        assert any(x.startswith("MIGRATION AB common 77 different_sid 18 ") for x in l)
assert (owner_total,endpoint_total,ancestor_total)==(5492,3730,590)
print("PASS ownership",owner_total,endpoint_total,ancestor_total)

def account(job,total):
    profile(job,total)
    l=read(job)
    held,=rows(l,"HELD")
    forced,=[r for r in rows(l,"WORKLOAD") if field(r,"mode")=="forced"]
    assert int(field(forced,"reads"))==total and int(field(held,"opens"))<int(field(forced,"opens"))
    assert l.index(held)<l.index(rows(l,"PENDING")[0])<l.index(forced)
    snapshots=rows(l,"SNAPSHOT")
    assert len(snapshots)==2
    sums={}
    for mode,steps in [
        ("seed",["archive","including_index"]),
        ("indexed",["recover","discovery","plan","archive","publication","commit"]),
        ("forced",["archive"]),
        ("walk",["archive"]),
        ("native",["discovery","archive"])]:
        chunks=[r for r in rows(l,"RESOURCE") if field(r,"mode")==mode]
        assert [field(r,"step") for r in chunks]==steps
        if mode=="seed":chunks=chunks[1:]
        agg={k:sum(float(field(r,k)) for r in chunks) for k in ("ms","cpu_ms","read_B","write_B","driver_read_B","driver_write_B")}
        sums[mode]=agg["ms"]
        print("COST",job,mode,agg)
    print("BEFORE_ORACLE",job,sums["indexed"]/1000,"WITH_ORACLE",(sums["indexed"]+sums["forced"])/1000,"SHARED_B",snapshots[-1].split()[-1])

account(162289034509,9065282)
account(162289034489,9268755)
for job,opened,started in ((162289034509,484,254),(162289034489,469273,341460)):
    l=read(job)
    held,=rows(l,"HELD")
    walk,=[r for r in rows(l,"WORKLOAD") if field(r,"mode")=="walk"]
    assert int(field(held,"opens"))==opened
    assert int(field(held,"reads"))==int(field(walk,"reads"))==started
    assert all(int(r.split()[2])==18 for r in rows(l,"SAMPLE_RESTORE"))
    assert rows(l,"ROLLING_VERIFIED")[0].endswith("candidate=6c1a7df7967ffc6bc1025d9bce1e721197c82f45")
    assert int(field(rows(l,"SEALED")[-1],"watches"))==0
print("PASS both full profiles with held proposals, three controls and bounded restores")
