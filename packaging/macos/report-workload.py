"""Summarize matched macOS trials. No time gate based on a single noisy run."""
import json
import os
import re
import statistics
import sys
from pathlib import Path

root = Path(sys.argv[1])
modes = ["read", "stat", "sparse", "clone", "events", "ordinary", "metadata", "cached"]
phases = ["initial", "noop", "byte", "append", "holes", "churn", "fragment", "steady"]
samples = {}
for mode in modes + ["large"]:
    trials = []
    for i in range(1, 2 if mode == "large" else 4):
        log = (root / f"{mode}-{i}.log").read_text()
        rows = {}
        for line in log.splitlines():
            if "WORKLOAD mode=" not in line:
                continue
            row = dict(x.split("=", 1) for x in line.split("WORKLOAD ")[1].split())
            phase = row.pop("phase")
            assert row.pop("mode") == mode and phase not in rows
            rows[phase] = {k: float(v) for k, v in row.items()}
        assert list(rows) == (["initial", "rewrite", "noop", "populate", "validate", "warm"] if mode == "large" else phases)
        rss = int(re.search(r"(\d+)\s+maximum resident set size", log)[1])
        trials.append({"phases": rows, "peak_rss": rss})
    samples[mode] = trials
(root / "measurements.json").write_text(json.dumps(samples, indent=2))
median = statistics.median
def metric(mode, key, phase=None):
    def get(t):
        rows = t["phases"]
        if key == "rss":
            return t["peak_rss"]
        if phase:
            return rows[phase][key]
        if key == "disk":
            return max(x[key] for x in rows.values())
        return sum(x[key] for x in rows.values())
    return median(get(t) for t in samples[mode])

report = ["## APFS workload medians", "",
          "Eight backups per mixed trial, three separate processes per mode. RSS includes verification. Disk covers repository and cache. Large is one separate 2 TiB trial.",
          "", "| Mode | Wall s | CPU s | RSS MiB | Disk MiB | Open calls | Sent MiB | Received MiB |",
          "|---|---:|---:|---:|---:|---:|---:|---:|"]
for mode in samples:
    def m(k):
        return metric(mode, k)
    report.append(f"| {mode} | {m('ms')/1000:.3f} | {m('cpu_ms')/1000:.3f} | {m('rss')/2**20:.1f} | {m('disk')/2**20:.1f} | {m('opens'):.0f} | {m('sent')/2**20:.2f} | {m('received')/2**20:.2f} |")
for key in ["ms", "cpu_ms", "sent", "received", "opens", "clone_bytes", "ref_hits"]:
    report += ["", f"### {key}", "", "| Phase | " + " | ".join(modes) + " |", "|---|"+"---:|"*len(modes)]
    for phase in phases:
        report.append(f"| {phase} | " + " | ".join(f"{metric(mode,key,phase):.1f}" for mode in modes) + " |")
for phase in phases:
    assert len({metric(mode, "logical", phase) for mode in modes}) == 1, phase
assert metric("cached","ref_hits") > 0
assert metric("events","opens","noop") < metric("stat","opens","noop")
report += ["", "### Trade-offs to review", ""]
for old, new in zip(modes, modes[1:]):
    for key, floor in [("ms", 100), ("cpu_ms", 100), ("rss", 32<<20), ("sent", 1<<20), ("received", 1<<20), ("disk", 16<<20)]:
        for phase in ([None] if key in ("rss","disk") else [None]+phases):
            a,b=metric(old,key,phase),metric(new,key,phase)
            if b > 1.25*a and b-a > floor:
                msg=f"{old} to {new} ({phase or 'total'}) {key} increased from {a:.1f} to {b:.1f}"
                print("::warning::"+msg)
                report.append("- "+msg)
text="\n".join(report)+"\n"
print(text)
(root/"summary.md").write_text(text)
with open(os.environ["GITHUB_STEP_SUMMARY"],"a") as summary:
    summary.write(text)
