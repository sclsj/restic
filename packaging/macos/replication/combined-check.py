"""Check the fixed five-way archive and restore comparison, including negative controls."""
from pathlib import Path
import json
import re
import sys
from matrix import fields

if not __debug__:
    raise RuntimeError("assertions required")
log = Path(sys.argv[1])
lines = log.read_text().splitlines()
phase = "mutation-fuzz-9127"

def one(prefix):
    matches = [line for line in lines if line.startswith(prefix)]
    assert len(matches) == 1, (prefix, len(matches))
    return matches[0]

def meter(mode, step):
    return fields(one(f"RESOURCE phase={phase} mode={mode} step={step} "))

assert fields(one("NATIVE "))["accepted"] == "true"
assert not any(line.startswith("FALLBACK ") for line in lines)
assert one("STREAM ").endswith("err=<nil>")
count = one("COUNTS ").split()
skips = [l.split()[1] for l in lines if l.startswith("UNSUPPORTED ")]
assert count[1:4] == ["723", "applied", "722"] and skips == ["name-exchange"] or count[1:4] == ["723","applied","723"] and not skips
assert one("FINISHED ") == f"FINISHED phase={phase} modes=5 failed=false"
assert len([l for l in lines if l.startswith("DARWIN_METADATA_OK ")]) == 5
assert len([l for l in lines if l.startswith("RESTORE ")]) == 5
assert len([l for l in lines if l.startswith("RESULT ")]) == 5
for mode in ("seed", "replication", "combined"):
    mapping = fields(one(f"MAPPING phase={phase} mode={mode} "))
    assert mapping["missing"] == "0" and mapping["err"] == "<nil>"
for mode in ("walk","native","replication"):
    fault = fields(one(f"SUPPRESSED phase={phase} mode=silent-{mode} "))
    assert int(fault["differences"]) == (0 if mode=="replication" else 26)
report = []
for mode in ("forced","walk","native","replication","combined"):
    row = fields(one(f"RESULT phase={phase} mode={mode} "))
    assert row["equal"] == row["tree_equal"] == "true"
    assert row["fallback"] == "false" and row["differences"] == "0"
    assert re.fullmatch(r"[0-9a-f]{64}",row["tree"])
    assert re.fullmatch(r"RESTORE \w+ entries [1-9]\d* byte_or_link_diff 0 metadata_or_other_diff 0 versus_forced 0 \[\]",one(f"RESTORE {mode} "))
    assert one(f"WITNESSES {mode} ").startswith(f"WITNESSES {mode} verified 71 changed 71 silent_changed 26 ")
    stages = [meter(mode,"archive")]
    if mode in ("native","combined"):
        stages.append(meter("native","discovery"))
    if mode in ("replication","combined"):
        stages.extend([meter("replication","discovery"),meter("replication","join"),meter(mode,"commit")])
    totals = {k:round(sum(float(s[k]) for s in stages),3) for k in ("ms","cpu_ms","read_B","write_B")}
    report.append(dict(mode=mode,tree=row["tree"],totals=totals,stages=stages))
    print("GUARDED_COST",mode,totals)
assert len({r["tree"] for r in report})==1
log.with_name("results.json").write_text(json.dumps(report,indent=2))
