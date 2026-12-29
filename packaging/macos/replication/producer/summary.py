"""Read only this run's receipts; never count incomplete shards as clean."""
import json
import os
from pathlib import Path


def inspect(seed, version, build):
    base = Path("evidence")
    for stage in ("final", "middle", "first"):
        folder = base / f"{stage}-macos-{version}-{seed}-{os.environ['GITHUB_RUN_ATTEMPT']}"
        receipt = folder / ("events.jsonl" if stage == "final" else stage + ".jsonl")
        if receipt.is_file():
            break
    else:
        return ("missing", 0, 0, 0, 0)
    rows = [json.loads(line) for line in receipt.read_text().splitlines()]
    assert rows and all(row["seed"] == seed and row["build"] == build and row["sha"] == os.environ["GITHUB_SHA"] for row in rows)
    checks = [row for row in rows if row["event"] == "comparison"]
    initial = [row for row in checks if row["trial"] == 0]
    windows = [row for row in rows if row["event"] == "window"]
    silent = sum(value for row in initial for key, value in row["counts"].items() if key.startswith("native_silent_"))
    status = "partial"
    if stage == "final" and rows[-1]["event"] == "complete":
        assert [row["pair"] for row in initial] == ["AB", "BC", "AC"]
        assert [row["epoch"] for row in windows] == [2, 3]
        assert all(row["seconds"] >= minimum and row["ticks"] > 0 and row["trials"] > 0
                   for row, minimum in zip(windows, (960, 60)))
        assert {row["pair"] for row in checks if row["trial"]} == {"AB", "BC", "AC"}
        assert sum(row["trials"] for row in windows) == len(checks) - len(initial)
        status = "review" if rows[-1]["questions"] else "clean"
    questions = sum(row["counts"].get(reason, 0) for row in checks for reason in
                    ("unresolved", "no_signal", "replay_mismatch", "mapping_disagreement"))
    assert not (questions and status == "clean")
    return status, len(checks), silent, questions, sum(row["seconds"] for row in windows) / 60


lines = ["## Frozen APFS stream soak", "",
         "Silent counts are changed streams missed by the native control with unchanged stat fields, counted once per pair. Replays repeat pairs while live files diverge. Questions require inspection, not a conclusion about Apple's producer.", "",
         "| Seed | macOS | Evidence | Comparisons | Silent | Questions | Writer minutes |",
         "|---:|---:|---|---:|---:|---:|---:|"]
clean = 0
for seed in range(10, 28):
    for version, build in ((15, "24H241"), (26, "25G342")):
        try:
            status, checks, silent, questions, minutes = inspect(seed, version, build)
        except (AssertionError, ValueError, TypeError, KeyError, OSError) as error:
            print(seed, version, repr(error))
            status, checks, silent, questions, minutes = "invalid", 0, 0, 0, 0
        clean += status == "clean"
        lines.append(f"| {seed} | {version} | {status} | {checks} | {silent} | {questions} | {minutes:.1f} |")
lines.insert(1, f"\n**{clean}/36 clean shards.** Inspect partial or flagged jobs before drawing conclusions.")
body = "\n".join(lines) + "\n"
Path("summary.md").write_text(body)
with open(os.environ["GITHUB_STEP_SUMMARY"], "a") as output:
    output.write(body)
if clean != 36:
    raise SystemExit("Not all shards verified")
