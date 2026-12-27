"""Build the fixed hosted matrix and check each phase independently."""
from collections import Counter
import json
import os
from pathlib import Path
import re
import sys

MODES = ("forced", "walk", "native", "replication")


def phases(case):
    groups = {
        "writers-series": ("writers", "open settled flush burst closed"),
        "locality": ("locality", "fill validate warm one ten-local ten-scattered hundred-local hundred-scattered thousand-local thousand-scattered permissions false-positives atomic half rewrite-all swap-trees settled"),
        "mixed": ("mixed", "noop byte append holes churn fragment steady"),
        "2tib": ("2tib", "rewrite noop populate validate warm"),
        "growth-short": ("growth-short", "extend extend-warm rewrite-grow rewrite-grow-warm"),
        "growth-long": ("growth-long", "extend extend-warm rewrite-grow rewrite-grow-warm"),
        "short": ("short", "quiet without-wide first warm"),
        "short-single": ("short-single", "quiet without-wide first warm"),
        "long": ("long", "quiet first warm"),
    }
    if case in groups:
        prefix, suffixes = groups[case]
        return [prefix + "-" + suffix for suffix in suffixes.split()]
    if not re.fullmatch(r"mutation-fuzz-[0-9]+|parallel-(10000|100000|2000000)|legacy-(pilot|minimal|metadata|mixed|append|large)|scale-(100000|500000|10000000(-paced)?)|volume-(short|long)(-warm)?|chain|forkids|forkgap|unexclude|challenge|split|smoke", case):
        raise ValueError(case)
    return [case]


def plan():
    config = json.loads(Path(__file__).with_name("campaign.json").read_text())
    cases = []
    for name in ("candidate", "fixtures"):
        revision = config.pop(name)
        if not re.fullmatch("[a-f0-9]{40}", revision):
            raise ValueError(name)
        print(f"{name}={revision}")
    for runner, scenarios in config.items():
        if runner not in ("macos-15", "macos-26") or len(set(scenarios)) != len(scenarios):
            raise ValueError(runner)
        for scenario in scenarios:
            phases(scenario)
            cases.append(dict(os=runner, scenario=scenario))
    if not cases:
        raise ValueError("empty campaign")
    print("matrix=" + json.dumps(dict(include=cases), separators=(",", ":")))


def fields(line):
    return dict(item.split("=", 1) for item in line.split() if "=" in item)


def check(case, log):
    expected = phases(case)
    done, queries, restore, metadata = [], [], [], 0
    results, metrics, native_ms = {}, {}, {}
    current = None
    for line in log.splitlines():
        if line.startswith("NATIVE "):
            row = fields(line)
            if row["accepted"] != "true":
                raise ValueError(line)
            current = row["phase"]
            queries.append(current)
            native_ms[current] = float(row["ms"])
        elif "WORKLOAD mode=" in line:
            row = fields(line.split("WORKLOAD ", 1)[1])
            key = row["phase"], row["mode"]
            if key in metrics:
                raise ValueError(f"duplicate measurement {key}")
            metrics[key] = row
        elif line.startswith("RESULT "):
            row = fields(line)
            key = row["phase"], row["mode"]
            if key in results or row["phase"] != current or row["equal"] != "true" or row["fallback"] != "false" or row["differences"] != "0":
                raise ValueError(line[:360])
            if row["tree_equal"] != "true" and int(row["rechunked"]) == 0:
                raise ValueError("unequal trees without a verified alternate file layout")
            results[key] = row
        elif line.startswith("RESTORE "):
            if not re.match(r"^RESTORE (forced|walk|native|replication) entries [1-9][0-9]* byte_or_link_diff 0 metadata_or_other_diff 0 versus_forced 0 ", line):
                raise ValueError(line[:360])
            restore.append((current, line.split()[1]))
        elif line.startswith("SPARSE_VERIFIED "):
            if case not in ("2tib","growth-short","growth-long"):
                raise ValueError(line)
            restore.append((current,line.split()[1]))
        elif line.startswith("DARWIN_METADATA_OK "):
            metadata += 1
        elif line.startswith("FINISHED "):
            row = fields(line)
            if row["modes"] != "4" or row["failed"] != "false":
                raise ValueError(line)
            done.append(row["phase"])
    keys = [(p, mode) for p in expected for mode in MODES]
    if done != expected or queries != expected or set(results) != set(keys):
        raise ValueError(f"missing, duplicate or unexpected phases: {done}, queries {queries}, results {list(results)}")
    if case in ("split","smoke","parallel-10000","2tib","growth-short","growth-long") or case.startswith(("writers-", "mutation-")):
        if Counter(restore) != Counter(keys) or metadata != len(keys):
            raise ValueError("missing independent restore/metadata checks")
    if case.startswith("mutation-"):
        counts = re.findall(r"^COUNTS (\d+) applied (\d+) ", log, re.M)
        skipped = re.findall(r"^UNSUPPORTED (\S+)", log, re.M)
        if counts not in ([("723", "723")], [("723", "722")]) or skipped != ([] if counts[0][1] == "723" else ["name-exchange"]):
            raise ValueError(f"unexpected mutation coverage {counts} {skipped}")
    if case in ("split","mutation-fuzz-9127") and not re.search(r"^SUPPRESSED .*mode=silent-replication differences=0 ",log,re.M):
        raise ValueError("missing independent suppression experiment")
    resources = {}
    for line in log.splitlines():
        if line.startswith("RESOURCE "):
            row = fields(line)
            resources[row["phase"],row["mode"],row["step"]] = row
    if any(line.startswith("FALLBACK ") for line in log.splitlines()):
        raise ValueError("fallback, not a replication performance result")
    if len(re.findall(r"^MAPPING .* mode=(seed|replication) .* missing=0 .*err=<nil>",log,re.M))!=2*len(expected):
        raise ValueError("missing mapping or incomplete identities")
    report = []
    for phase, mode in keys:
        row = metrics[phase, mode]
        report.append(dict(phase=phase, mode=mode, archive_ms=float(row["ms"]),
                           query_ms=float(resources[phase,mode,"discovery"]["ms"]) if mode in ("replication","native") else 0,
                           resources=[v for (p,m,_),v in resources.items() if p==phase and m==mode],
                           cpu_ms=float(row["cpu_ms"]), **{k:int(row[k]) for k in
                           ("allocated", "opens", "reads", "logical", "new_data", "puts", "sent", "gets", "received", "disk")},
                           tree=results[phase, mode]["tree"], rechunked=int(results[phase, mode]["rechunked"])))
    return report


if __name__ == "__main__":
    if sys.argv[1] == "plan":
        plan()
    else:
        path = Path(sys.argv[2])
        case = sys.argv[1]
        report = check(case, path.read_text())
        path.with_name("results.json").write_text(json.dumps(report, indent=2))
        print(f"Verified {len(report)} results on {len(phases(case))} frozen pairs.")
