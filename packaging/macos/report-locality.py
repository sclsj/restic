"""Check measured work for every trial, then summarize the matched states."""
import json
import os
import re
import sys
from pathlib import Path
from statistics import median

root = Path(sys.argv[1])
modes = ["walk", "precise", "summaries", "coarse"]
# File saver calls under precise and whole-leaf invalidation respectively.
expected = {
    "initial": (10000, 10000), "fill": (0, 0), "validate": (0, 0), "warm": (0, 0),
    "one": (1, 100), "ten-local": (10, 100), "ten-scattered": (10, 1000),
    "hundred-local": (100, 100), "hundred-scattered": (100, 10000),
    "thousand-local": (1000, 1000), "thousand-scattered": (1000, 10000),
    "permissions": (100, 10000), "false-positives": (100, 10000),
    "atomic": (100, 1000), "half": (5000, 10000), "rewrite-all": (10000, 10000),
    "swap-trees": (200, 200), "settled": (0, 0),
}
trials = []
for i in range(1, 4):
    log = (root / f"locality-{i}.log").read_text()
    verified = re.findall(r"LOCALITY phase=(\S+) files=10000 ", log)
    assert verified == list(expected), (i, verified)
    rows = {phase: {} for phase in expected}
    for line in log.splitlines():
        if "WORKLOAD mode=" not in line:
            continue
        row = dict(x.split("=", 1) for x in line.split("WORKLOAD ")[1].split())
        phase, mode = row.pop("phase"), row.pop("mode")
        assert mode in modes and mode not in rows[phase]
        metrics = {k: float(v) for k, v in row.items()}
        rows[phase][mode] = metrics
        if mode != "walk":
            want = expected[phase][int(mode == "coarse")]
            assert metrics["reads"] == want, (i, phase, mode, metrics["reads"], want)
        if phase in ("fill", "validate", "warm", "permissions", "false-positives", "swap-trees", "settled"):
            assert metrics["new_data"] == 0, (i, phase, mode, metrics)
    assert all(set(r) == set(modes) for r in rows.values())
    assert rows["warm"]["summaries"]["ref_hits"] > 0
    rss = int(re.search(r"(\d+)\s+maximum resident set size", log)[1])
    probes = {}
    for prefix, policy, wall, cpu in re.findall(
            r"PATH_PROBE root=(\S+) policy=(\S+) paths=10000 skipped=9900 wall_ms=([.\d]+) cpu_ms=([.\d]+)", log):
        probes[f"{prefix}/{policy}"] = [float(wall), float(cpu)]
    assert len(probes) == 4, probes
    trials.append({"rows": rows, "combined_peak_rss": rss, "probes": probes})
(root / "locality.json").write_text(json.dumps(trials, indent=2))

def value(phase, mode, key):
    return median(t["rows"][phase][mode][key] for t in trials)

lines = ["## Where the changes land", "",
         "Each trial uses one source and four independent repositories. "
         "Matched roots, verified source bytes and pack checks are required. "
         "These are archive timings with supplied invalidations. "
         "Peak RSS covers all four repositories and verification in one process.",
         "", "Combined peak RSS (MiB) " + ", ".join(f"{t['combined_peak_rss']/2**20:.1f}" for t in trials)]
for key in ["ms", "cpu_ms", "reads", "opens", "allocated", "sent", "received", "disk"]:
    lines += ["", f"### Median {key}", "", "| State | " + " | ".join(modes) + " |", "|---|" + "---:|"*4]
    for phase in expected:
        lines.append(f"| {phase} | " + " | ".join(f"{value(phase, mode, key):.2f}" for mode in modes) + " |")
lines += ["", "### Isolated canonical path checks in the frozen fixture", "",
          "| Path and policy | Wall ms | CPU ms |", "|---|---:|---:|"]
for name in sorted(trials[0]["probes"]):
    wall, cpu = (median(t["probes"][name][i] for t in trials) for i in (0, 1))
    lines.append(f"| {name} | {wall:.2f} | {cpu:.2f} |")
lines += ["", "### Trade-offs to review", ""]
for a, b in zip(modes, modes[1:]):
    for phase in expected:
        for key, floor in [("ms", 100), ("cpu_ms", 100), ("allocated", 32<<20),
                           ("sent", 1<<20), ("received", 1<<20), ("disk", 16<<20)]:
            x, y = value(phase, a, key), value(phase, b, key)
            if y > x*1.25 and y-x > floor:
                lines.append(f"- {phase}, {a} to {b}, {key} increased from {x:.1f} to {y:.1f}")
report = "\n".join(lines) + "\n"
print(report)
(root / "locality.md").write_text(report)
with open(os.environ["GITHUB_STEP_SUMMARY"], "a") as summary:
    summary.write(report)
