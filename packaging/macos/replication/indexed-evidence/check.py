"""Validate retained hosted results. Run from any directory with Python 3.11+."""
from pathlib import Path
import re

here=Path(__file__).parent
assert __debug__
modes=("forced","indexed","walk","native")
count=0
print("job,phase,mode,stage_ms,cpu_ms,proc_read_B,proc_write_B,high_water_B,opens,reads,archive_sent_B,archive_received_B")
for job,case,build,phases,sha in [
    (162192932151, "mutation", "24H241", "B", "86a3418b076bc08610130f7eb5f802290f13ea35"),
    (162192932149, "mutation", "25G342", "B", "86a3418b076bc08610130f7eb5f802290f13ea35"),
    (162192932214, "pressure", "24H241", "BC", "86a3418b076bc08610130f7eb5f802290f13ea35"),
    (162192932175, "pressure", "25G342", "BC", "86a3418b076bc08610130f7eb5f802290f13ea35"),
    (162195207615, "sparse", "24H241", "BC", "493a9bfe3f6a7f355e5de20a5c842a2f8c54ac0a"),
    (162202936062, "sparse", "25G342", "BC", "f9d185963e10b9fc111d42108aab7e43bebfea49"),
    (162195207557, "growth", "24H241", "BCD", "493a9bfe3f6a7f355e5de20a5c842a2f8c54ac0a"),
    (162195207599, "growth", "25G342", "BCD", "493a9bfe3f6a7f355e5de20a5c842a2f8c54ac0a"),
]:
    text=(here/f"{job}.txt").read_text()
    lines=text.splitlines()
    def matches(pattern):
        return [m for l in lines if (m:=re.fullmatch(pattern,l))]
    def one(pattern):
        m=matches(pattern)
        assert len(m)==1,(job,pattern,len(m))
        return m[0]
    one(r"BuildVersion:\s+"+build)
    one(f"ROLLING_VERIFIED steps={len(phases)} restores={4*len(phases)} candidate={sha}")
    assert len(matches("SEALED phase=.*"))==len(phases)+1
    assert len(matches("DARWIN_METADATA_OK .*"))==4*len(phases)
    for mode in modes:
        proof=(f"SPARSE_VERIFIED {mode} .*" if case in ("growth","sparse")
               else f"RESTORE {mode} entries [0-9]+ byte_or_link_diff 0 metadata_or_other_diff 0 versus_forced 0 .*")
        assert len(matches(proof))==len(phases),(job,proof)
        if case=="mutation":
            one(f"WITNESSES {mode} verified 71 changed 71 silent_changed 26 unchanged .*")
    if case=="mutation":
        one("COUNTS 723 applied 722 sampled_paths 0 .*")
        one("UNSUPPORTED name-exchange .*")
        one("BLIND_AUDIT phase=B native_stat_silent=26 direct_id=26 planned=26")
    if case=="pressure":
        assert len(matches("REAL_MAPPED_CHANGES data=12 forks=12 outside=1"))==2
    if case=="sparse":
        assert len(matches("SPARSE_VERIFIED .* files 64 logical 2199023255552 bytes_per_side [0-9]+"))==4*len(phases)
    def fields(line):
        return dict(re.findall(r"(\w+)=([^ ]+)",line))
    for i,phase in enumerate(phases,1):
        pending=one(f"PENDING phase={phase} tree=([0-9a-f]{{64}}) published={i} .* fallback=false")
        done=one(f"CHAIN phase={phase} tree={pending[1]} modes=4")
        held=one(f"HELD mode=indexed phase={phase} .*")
        forced=one(f"WORKLOAD mode=forced phase={phase} .*")
        assert lines.index(held[0])<lines.index(pending[0])<lines.index(forced[0])<lines.index(done[0])
        for mode in modes:
            steps=["archive"]
            if mode=="indexed":steps+=["recover","discovery","plan","publication","commit"]
            if mode=="native":steps+=["discovery"]
            rows=[fields(one(f"RESOURCE phase={phase} mode={mode} step={s} .*")[0]) for s in steps]
            w=fields(one(f"(?:WORKLOAD|HELD) mode={mode} phase={phase} .*")[0])
            print(job,phase,mode,*(round(sum(float(row[k]) for row in rows),3) for k in ("ms","cpu_ms","read_B","write_B")),
                  max(int(row["rss_B"]) for row in rows),*(w[k] for k in ("opens","reads","sent","received")),sep=",")
            count+=1
print("RESTORES_VERIFIED",count)
