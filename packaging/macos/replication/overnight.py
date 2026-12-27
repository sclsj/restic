"""Plan a single hosted run and summarize verified results without discarding failed rows."""
import ast
import csv
import json
import os
from pathlib import Path
import subprocess
import sys
from matrix import phases

# Three slots for long comparisons and two for independent shorter checks.
large = [(15, "volume-short"), (15, "volume-long"), (26, "scale-10000000"), (26, "volume-long-warm"), (26, "volume-short-warm")]
stress = [(15, "restart"), (26, "check"), (15, "challenge"), (15, "unexclude"), (15, "forkgap"), (15, "writers-series"), (26, "growth-long"), (15, "2tib"), (26, "locality"), (15, "parallel-2000000"), (15, "growth-short"), (26, "mixed"), (15, "parallel-10000"), (26, "scale-500000")]
stress += [(version, f"mutation-fuzz-{seed}") for seed in (1973, 4099, 65537, 104729, 20261227, 987654321) for version in (15, 26)]

def plan():
    for path in Path(".").glob("*.py"):
        ast.parse(path.read_text(), filename=str(path))
    for path in ("shadow.sh", "restart.sh", "check.sh"):
        subprocess.run(["bash", "-n", path], check=True)
    assert len(set(large + stress)) == len(large + stress)
    for job, os_label in [(161170584322, "macos-26"), (161170584612, "macos-15")]:
        info = json.loads(subprocess.check_output(["gh", "api", f"repos/sclsj/restic/actions/jobs/{job}"]))
        assert info["conclusion"] == "success" and info["status"] == "completed", job
        assert info["head_sha"] == "8979bc4b7ac51a8d801cdb7d970e3c294a35a967" and info["name"] == "mutation-fuzz-9127 / " + os_label
        print("Historical restore and negative control passed", info["html_url"])
    with open(os.environ["GITHUB_OUTPUT"], "a") as output:
        for group, jobs in (("large", large), ("stress", stress)):
            rows = []
            for version, case in jobs:
                if case not in ("check", "restart"):
                    phases(case)
                rows.append(dict(os=f"macos-{version}", scenario=case))
            print(group + "=" + json.dumps({"include": rows}), file=output)

def report(folder):
    lines = ["## APFS overnight comparisons", "", "Each time in seconds includes archive publication and the method's change discovery. The indexed and neighborhood columns exclude the extra forced reread required for safety. Full-scale checks compare trees. Restore counts refer to separate checks against the frozen source.", "", "| Mac | Case or phase | Evidence | Forced | Walk | Indexed | Neighborhood | Restores |", "|---|---|---|---:|---:|---:|---:|---:|"]
    missing = []
    results = []
    modes = ("forced", "walk", "indexed", "neighborhood")
    for version, case in large + stress:
        name = f"macos-{version}-{case}"
        try:
            root = max(folder.glob(name + "-[0-9]*"), key=lambda p: int(p.name.rsplit("-",1)[1]))
            assert (root / "verified.txt").read_text().strip() == os.environ["GITHUB_SHA"]
            log = (root / "result.log").read_text()
            if case in ("restart", "check"):
                assert ("RESTART_OK" if case == "restart" else "REPLICATION_CLI_OK") in log.splitlines()
                lines.append(f"| {version} | {case} | passed | | | | | |")
                continue
            data = json.loads((root / "results.json").read_text())
            expected = phases(case)
            assert len(data) == len(expected) * 4
            assert not any(x.startswith(("FALLBACK ", "REJECTED ")) for x in log.splitlines())
            pair_rows = []
            for phase in expected:
                rows = {r["mode"]: r for r in data if r["phase"] == phase}
                assert set(rows) == set(modes)
                assert rows["indexed"]["tree"] == rows["neighborhood"]["tree"] == rows["forced"]["tree"]
                times = [(rows[m]["archive_ms"] + rows[m]["query_ms"]) / 1000 for m in modes]
                count = log.count("\nDARWIN_METADATA_OK ")
                assert count in (0, len(expected) * 4)
                label = "same tree" if rows["walk"]["tree"] == rows["forced"]["tree"] else "verified rechunking"
                pair_rows.append(f"| {version} | {phase} | {label} | " + " | ".join(f"{v:.2f}" for v in times) + f" | {count // len(expected)} |")
            lines.extend(pair_rows)
            results.extend(dict(os=version, case=case, **{k:v for k,v in row.items() if k != "resources"}) for row in data)
        except (AssertionError, OSError, KeyError, ValueError, TypeError) as error:
            print("Unavailable or rejected result", name, repr(error))
            missing.append(name)
            lines.append(f"| {version} | {case} | **inspect job** | | | | | |")
    lines.insert(2, f"Validated {len(large + stress) - len(missing)} of {len(large + stress)} macOS jobs. Inspect incomplete and rejected runs in the job list.\n")
    if results:
        with open("measurements.csv", "w", newline="") as f:
            writer = csv.DictWriter(f, fieldnames=list(results[0]))
            writer.writeheader()
            writer.writerows(results)
    body = "\n".join(lines) + "\n"
    Path("summary.md").write_text(body)
    with open(os.environ["GITHUB_STEP_SUMMARY"], "a") as f:
        f.write(body)
    if missing:
        raise SystemExit(f"Missing or unverified jobs {missing}")

if __name__ == "__main__":
    if sys.argv[1] == "plan":
        plan()
    elif sys.argv[1] == "report":
        report(Path(sys.argv[2]))
    else:
        raise SystemExit("unknown action")
