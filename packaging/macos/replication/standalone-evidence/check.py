"""Consistency checks on reduced hosted observations. No producer invoked here."""
from pathlib import Path
from collections import Counter
import re
CONTRACT_JOBS=[162479177095,162479177536,162479177719]
GUARDED_CONTRACTS=[162528565202,162528565686,162528565848]
MAC_JOBS=[162470272444,162470272481,162470272514,162470272383,162470272535,162470272387,162471862247,162471862331,162471862340,162471862344,162471862354,162471862360,162471862392,162471862419,162476690330,162476690389]
GUARDED_MACS=[162529139153,162529139161,162529139249,162529139257,162529139289,162529139363]
SCENARIOS=["mutation","pressure","damage","boundary","missing","absent","policy","retired"]
root=Path(__file__).parent
assert __debug__
def read(job):
    return (root/(str(job)+".txt")).read_text().splitlines()

builds={"24H241","25G342"}
contract_builds=[]
for job in CONTRACT_JOBS+GUARDED_CONTRACTS:
    a=read(job)
    contract_builds.extend(l.split()[-1] for l in a if l.startswith("BuildVersion:"))
    if any(l.startswith("BuildVersion:") for l in a):
        for pkg in ("internal/apfs","internal/archiver","cmd/restic"):
            assert any(l.startswith("ok ") and "github.com/restic/restic/"+pkg+"\t" in l for l in a)
    for why in ("denied","vanished","zero-stream","inconsistent-stream"):
        assert f"CONTRACT_REJECT {why} reopened=true parent_only=true" in a
    if job in GUARDED_CONTRACTS:
        for fault in ("missing-alias","missing-ancestor","missing-watch","lost-posting","changed-base","missing-component"):
            assert f"CONTRACT_REJECT {fault} reopened=true parent_only=true" in a
    for i in range(1,25):
        line,=[l for l in a if l.startswith(f"CONTRACT step={i} ")]
        assert line.endswith(" equal=true")
        if i%6==0:assert " full=true files=131 reused=0 " in line
        else:assert " full=false " in line
    for entry in ("CONTRACT_LOST_ACK committed=false new=0 attempts=1",
                  "CONTRACT_LOST_ACK committed=true new=1 attempts=1",
                  "CONTRACT_AFTER_LOSS full=true files=131 equal=true",
                  "CONTRACT_AFTER_LOSS full=false files=2 equal=true"):
        assert entry in a
    for test in ("IndependentContract","BoundedIndexInterrupted","IndexedReceipts","IndexedRecordContract"):
        assert any("PASS: Test"+test+" " in l for l in a)
if len(CONTRACT_JOBS)>1:assert set(contract_builds)==builds

docs=set()
for job in (162447646202,162447646693):
    rows=read(job)
    build,=[l.split()[-1] for l in rows if l.startswith("BuildVersion:")]
    docs.add(build)
    for pair in ("ZA","AB","BC","AC","ZB","ZC"):
        assert sum(l.startswith("DOC_REPLAY "+pair+" ") and l.endswith(" True") for l in rows)==1
        assert f"CATALOG_DIFF {pair} 0 {{}}" in rows
    assert sum(l.startswith("COMPOSITION ") and l.endswith(" 0") for l in rows)==3
    assert any("(28, 52, 17, 48, True, True, True)" in l for l in rows)
    assert "CATALOG_OK" in rows
assert docs==builds

cases=Counter()
counts=Counter()
for job in MAC_JOBS+GUARDED_MACS:
    rows=read(job)
    build,=[l.split()[-1] for l in rows if l.startswith("BuildVersion:")]
    def select(prefix):
        return [l for l in rows if l.startswith(prefix)]
    def one(prefix):
        line,=select(prefix)
        return line
    def value(line,field):
        return re.search(r"(?:^| )"+field+r"=([^ ]+)",line)[1]
    case=value(one("INDEPENDENT phase=B "),"case")
    cases[build,case,job in GUARDED_MACS]+=1
    n={"mutation":1,"continuity":24}.get(case,2)
    assert len(select("INDEPENDENT "))==n
    assert len(select("SEALED "))==n+1
    restores=4*n-int(case=="retired")
    assert len(select("DARWIN_METADATA_OK "))==restores
    assert len(select("RESTORE "))==restores
    assert len(select("WORKLOAD mode=forced "))==n
    assert len(select("CHAIN "))==n
    assert one("ROLLING_VERIFIED ").startswith(f"ROLLING_VERIFIED steps={n} restores={restores} ")
    recover=case in {"damage","policy","missing","absent","retired"}
    assert len(select("FALLBACK "))==int(recover)
    if recover:assert "action=full-rebuild" in one("FALLBACK phase=B ")
    if case=="mutation":
        assert len(select("COUNTS 723 applied 722 sampled_paths 0 "))==1
        assert len(select("WITNESSES "))==4
        assert all(" verified 71 changed 71 silent_changed 26 " in l for l in select("WITNESSES "))
        assert "BLIND_AUDIT phase=B native_stat_silent=26 direct_id=26 planned=26" in rows
    if case in ("damage","absent","missing","policy","pressure"):
        assert len(select("REAL_MAPPED_CHANGES data=12 forks=12 outside=1"))==2
    if case=="retired":
        assert rows.index("SOURCE_RETIRED A absent=true BC=present")<rows.index(one("FALLBACK phase=B "))
        assert "NATIVE_UNAVAILABLE phase=B reason=retired" in rows
        assert "missing from confirmed inventory" in one("FALLBACK phase=B ")
    if case=="boundary":assert len(select("BOUNDARY_EVIDENCE "))==1
    if case=="continuity":
        assert len(select("ROLLBACK_OK "))==n
        assert sum("verified_mapped_changes 5" in l for l in select("GENERATION "))==8
    for i,label in enumerate("BCDEFGHIJKLMNOPQRSTUVWXY"[:n],1):
        def line(tag):
            return one(tag+" phase="+label+" ")
        pending,seal,pub,force,end=[line(tag) for tag in ("PENDING","SEALED","INDEPENDENT","WORKLOAD mode=forced","CHAIN")]
        assert rows.index(pending)<rows.index(seal)<rows.index(pub)<rows.index(force)<rows.index(end)
        assert value(pub,"tree")==value(pending,"tree")==value(end,"tree")
        assert value(pending,"published")==str(i)
        assert value(pub,"case")==case and value(pub,"forced_started")=="false"
        full=recover and i==1
        assert value(pub,"fallback")==value(pending,"fallback")==str(full).lower()
        if full:
            assert value(seal,"reused_dirs")==value(seal,"reused_leaves")=="0"
            assert int(value(seal,"files"))>0
        else:
            assert int(value(seal,"reused_dirs"))+int(value(seal,"reused_leaves"))>0
            audit=line("BLIND_AUDIT")
            assert value(audit,"native_stat_silent")==value(audit,"planned")
        segment=rows[rows.index(force):rows.index(end)]
        restored=[l for l in segment if l.startswith("RESTORE ")]
        expected=["forced","indexed","native","walk"]
        if case=="retired" and i==1:expected.remove("native")
        assert int(value(end,"modes"))==len(expected)
        assert sorted(l.split()[1] for l in restored)==expected
        assert all(l.endswith(" byte_or_link_diff 0 metadata_or_other_diff 0 versus_forced 0 []") for l in restored)
        assert sum(l.startswith("DARWIN_METADATA_OK ") for l in segment)==len(expected)
        counts["rebuild" if full else "selective"]+=1
        counts["restores"]+=len(expected)
    print(job,build,case,n)
expected_cases=Counter((b,c,False) for b in builds for c in SCENARIOS)
expected_cases.update((b,c,True) for b in builds for c in ("damage","pressure","mutation"))
assert cases==expected_cases
print("QUALIFIED_OBSERVATIONS",dict(counts))


# The following measurements cover the small guarded-plan tests, not
# workstation profiles. Do not time or count damaged-index cases as fast.
for job in GUARDED_MACS:
    ls=read(job)
    phases=[l for l in ls if l.startswith("INDEPENDENT ")]
    for pub in phases:
        case=re.search(r"case=(\w+)",pub)[1]
        if case=="damage":continue
        label=re.search(r"phase=(\w+)",pub)[1]
        ms=[]
        for mode,steps in (("walk",["archive"]),("native",["discovery","archive"]),
                           ("indexed",["recover","discovery","plan","archive","publication","commit"]),
                           ("forced",["archive"])):
            records=[dict(x.split("=",1) for x in l.split()[1:]) for l in ls if l.startswith(f"RESOURCE phase={label} mode={mode} ")]
            assert [r["step"] for r in records]==steps
            ms.append(round(sum(float(r["ms"]) for r in records),3))
        print("MEASURED_STAGES_MS",job,case,label,*ms)

# Prefix logs prove only the completed comparisons in a single uninterrupted
# job. Count complete mapping-audit runs separately from these partial ones.
def verify_cycle(job, transitions, complete):
    rows=read(job)
    def select(key):
        return [l for l in rows if l.startswith(key)]
    def one(key):
        line,=select(key)
        return line
    def field(line,key):
        return re.search(r"(?:^| )"+key+r"=([^ ]+)",line)[1]
    build=one("BuildVersion:").split()[-1]
    n=transitions
    assert len(select("SNAPSHOT "))==n+1
    assert len({s.split()[1] for s in select("SNAPSHOT ")})==n+1
    assert len(select("CHAIN "))==len(select("ROLLBACK_OK "))==len(select("INDEPENDENT "))==n
    assert not select("FALLBACK ")
    assert len(select("DARWIN_METADATA_OK "))==len(select("RESTORE "))==4*n
    assert len(select("ADVANCED "))==n+1
    assert len(select("SEALED "))==n+1
    total=0
    for i,label in enumerate("BCDEFGHIJKLMNOPQRSTUVWXY"[:n],1):
        def line(tag):
            return one(tag+" phase="+label+" ")
        pending,sealed,pub,force,end=[line(t) for t in ("PENDING","SEALED","INDEPENDENT","WORKLOAD mode=forced","CHAIN")]
        rollback=one("ROLLBACK_OK "+label+" ")
        assert rollback.endswith("same_plan=true old_complete=true")
        assert rows.index(pending)<rows.index(rollback)<rows.index(sealed)<rows.index(pub)<rows.index(force)<rows.index(end)<rows.index("ADVANCED "+label)
        assert field(pub,"tree")==field(pending,"tree")==field(end,"tree")
        assert field(pending,"published")==str(i)
        assert pub.endswith("fallback=false forced_started=false") and "fallback=false" in pending
        part=rows[rows.index(force):rows.index(end)]
        restored=[l for l in part if l.startswith("RESTORE ")]
        assert sorted(l.split()[1] for l in restored)==["forced","indexed","native","walk"]
        assert all(l.endswith(" byte_or_link_diff 0 metadata_or_other_diff 0 versus_forced 0 []") for l in restored)
        assert sum(l.startswith("DARWIN_METADATA_OK ") for l in part)==4
        assert field(line("BLIND_AUDIT"),"planned")==field(line("BLIND_AUDIT"),"native_stat_silent")
        if complete:
            fault=one("PLAN_FAULT_REJECTED "+label+" ")
            assert rows.index(pending)<rows.index(fault)<rows.index(rollback)
            audit=line("MAPPING_VERIFIED")
            assert audit in part
            assert int(field(audit,"entries"))==int(field(restored[0].replace("entries ","entries="),"entries"))+1
            assert int(field(audit,"watches"))>=64 and int(field(audit,"aliases"))>=1
            assert int(field(audit,"regular"))>1000 and int(field(audit,"split"))>=1
            total+=int(field(audit,"entries"))
    if complete:
        assert one("ROLLING_VERIFIED steps=6 restores=24 ")
        assert len(select("UNPINNED "))==7 and "CHAIN_OK" in rows
    else:
        assert not select("ROLLING_VERIFIED ")
    print("CYCLE",job,build,"complete",complete,"deltas",n,"restores",4*n,"mapping_rows",total)
    return build

assert {verify_cycle(162524584553,6,False),verify_cycle(162524584135,9,False)}==builds

audited_jobs=[162547957811,162547957288]
assert {verify_cycle(job,6,True) for job in audited_jobs}==builds
for job in audited_jobs:
    maps=[dict(pair.split("=",1) for pair in line.split()[1:]) for line in read(job) if line.startswith("MAPPING_VERIFIED ")]
    assert sum(int(row["entries"]) for row in maps)==6618
    assert sum(int(row["regular"]) for row in maps)==6210
    assert sum(int(row["aliases"]) for row in maps)==16
    assert sum(int(row["split"]) for row in maps)==12
    assert sum(int(row["watches"]) for row in maps)==404
    counts["selective"]+=6
    counts["restores"]+=24
print("COMPLETED_MAC_TRIALS",dict(counts))
assert counts==Counter(selective=40,restores=206,rebuild=12)
