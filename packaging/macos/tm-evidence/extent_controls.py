"""Recount silent changes and valid layout differences in the 1bdcd213 fixture logs."""
from collections import Counter
import re
import sys

if not __debug__:
    sys.exit("Enable assertions")
times = {}
open_rows = {}
counts = Counter()
matches = []
seen = set()
for line in sys.stdin:
    if m := re.search(r"\bTIMES (\w+) replay_ms=([\d.]+) native_ms=([\d.]+)", line):
        times[m[1]] = m[2], m[3]
    if m := re.search(r"\bWORKLOAD mode=(forced|extent-native) phase=open (ms=.*)", line):
        row = dict(pair.split("=", 1) for pair in m[2].split())
        open_rows[m[1]] = {k:row[k] for k in ("ms", "reads", "sent", "received")}
    if m := re.search(r"\bBuildVersion:\s+(\w+)", line):
        build = m[1]
    if m := re.search(r"\bRESULT (\S+) extent-native mismatches=(\d+).*tree_equal=(\w+)", line):
        matches.append((m[1], int(m[2]), m[3]))
    m = re.search(r"\bOBS (\w+) (\S+) (bytes=\S+ .*)", line)
    if not m:
        continue
    phase, path, values = m.groups()
    assert (phase, path) not in seen
    seen.add((phase, path))
    fields = dict(pair.split("=", 1) for pair in values.split())
    if (fields["bytes"], fields["stat"], fields["native"]) != ("true", "false", "false"):
        continue
    counts["silent_paths"] += 1
    counts["layout_changed_" + fields["ext"]] += 1
    counts["phase_" + phase] += 1
    counts["same_generation"] += int(len(set(fields["gen"].split(","))) == 1)
    counts["same_clone_id"] += int(len(set(fields["clone"].split(","))) == 1)
    counts["shm"] += int(path.endswith("/db-shm"))
    counts["wal"] += int(path.endswith("/db-wal"))
    counts["replay_false"] += int(fields["replay"] == "false")
print(build, dict(counts), matches)
assert len(matches) == 4 and counts["silent_paths"] > 0

assert set(times) == {k for k,_,_ in matches} == {"open", "settled", "burst", "closed"}
assert set(open_rows) == {"forced", "extent-native"}
print("replay_ms, native_ms", times)
print("open archive only", open_rows)
