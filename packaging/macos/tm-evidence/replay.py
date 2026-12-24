"""Read decoded GitHub job logs on stdin. No source or backend access."""
import ast
import json
from pathlib import PurePosixPath as Path
import re
import sys

lines = sys.stdin.read().splitlines()


def one(pattern):
    hits = [m for line in lines if (m := re.search(pattern, line))]
    if len(hits) != 1:
        raise ValueError((pattern, len(hits)))
    return hits[0]


def fields(line):
    return dict(re.findall(r"\b(\w+)=([\w.-]+)", line))


def differences(mode):
    row = one(r"RESULT phase=\S+ mode=" + mode + r" .* differences=(\d+) .* diff=\[(.*)\]$")
    names = {Path(ast.literal_eval(k)) for k in re.findall(r'"(?:[^"\\]|\\.)*"', row[2])}
    assert len(names) == int(row[1])
    return names


assert __debug__
objects = {}
for line in lines:
    if m := re.search(r'OBJECT (".*") native=(true|false)$', line):
        path = Path(ast.literal_eval(m[1]))
        assert path not in objects
        objects[path] = m[2] == "true"
assert objects
native = differences("native-raw")
events = differences("device")
hit = {p for p, flag in objects.items() if flag}
# A deliberately optimistic map from every positive current inode to *all* its
# in-scope names, provided by the forced census. No production skip decisions.
covered_parents = {p.parent for p in hit} | hit
missed = {p for p in native if p.parent not in covered_parents}
assert native <= objects.keys() and not native & hit
print("build", one(r"BuildVersion:\s+(\w+)")[1], "objects", len(objects), "hits", len(hit))
print("native_raw_and_device", len(native & events), "no_direct_parent_trigger", len(missed),
      "both_and_no_direct_parent_trigger", len(missed & events), "root_hit", Path("/src") in hit)
print("shared_differences", json.dumps(sorted(map(str, native & events))))
print("device_only", json.dumps(sorted(map(str, events - native))))
print("native_only", json.dumps(sorted(map(str, native - events))))
print("sqlite IDs", {str(p):v for p,v in objects.items() if p.parent == Path("/src/sqlite")})
n = fields(one(r"NATIVE phase=.* accepted=true .*")[0])
d = fields(one(r"HISTORY phase=\S+ method=device accepted=true .*")[0])
for mode in ("forced", "walk", "native", "native-raw", "device", "events-writers"):
    if mode == "events-writers" and not any("mode=events-writers " in x for x in lines):
        continue
    w = fields(one("WORKLOAD mode=" + mode + " .*")[0])
    r = one("RESTORE " + mode + r" entries (\d+) byte_or_link_diff (\d+) metadata_or_other_diff (\d+)")
    assert int(r[1]) + 1 == len(objects)
    cost = n if mode.startswith("native") else d if mode.startswith(("device", "events-")) else {}
    total = float(w["ms"]) + float(cost.get("ms", 0))
    print(mode, round(total, 3), *(w[k] for k in ("opens", "reads", "sent", "received", "disk")),
          "archive", len(differences(mode)), "restore", r[2], "all_fields", r[3])
