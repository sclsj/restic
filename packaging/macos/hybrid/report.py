"""Reduce a complete hosted job log from stdin to one independently checked JSON line per increment."""

import json
import re
import sys


def check(row):
    minimum = 512 if row["profile"] == "rolling" else 8192
    assert row["seed_cold"] >= minimum + 129
    methods = row["methods"]
    assert set(methods) == {"hybrid", "indexed", "forced"}
    full = methods["forced"]["probe"]
    assert full[4] >= minimum + 129 and full[2] >= 128
    for mode in ("hybrid", "indexed"):
        probe = methods[mode]["probe"]
        assert probe[4] == 0 and 0 < probe[2] < full[2]
        assert sum(probe[:2]) < sum(full[:2]) and probe[3] < full[3]
    assert row["verified_per_method"] >= (18 if row["profile"] in ("short", "long") else minimum + 129)
    assert row["old"] != row["new"] and re.fullmatch("[a-f0-9]{64}", row["tree"])
    assert row["hybrid_seconds"] == round(methods["hybrid"]["cli_seconds"] + row["sample_seconds"], 6)
    assert row["indexed_seconds"] == methods["indexed"]["cli_seconds"]


def reduce_log(job, stream):
    profile = build = seed = current = control = None
    results, evidence = [], []
    completed = False
    for line in stream:
        line = re.sub(r"^\S+Z ", "", line).strip()
        if line.startswith("BuildVersion:"):
            build = line.split()[-1]
        if line.startswith(("UNSUPPORTED ", "MUTATIONS ", "EXTENDED_WITNESSES ", "HISTORICAL_EFFECTS ", "STREAM_WITNESSES ", "STRESS_WITNESSES ", "WORKER_WITNESSES ", "SPARSE_WITNESSES ")):
            evidence.append(line)
        if line.startswith(("HYBRID_BOUNDARY ", "HYBRID native_ids=", "indexed delta ids=", "indexed mode=selective ")):
            assert current is not None
            current["discovery"].append(line)
        assert not line.startswith("indexed fallback:")
        if not line.startswith("BENCH {"):
            continue
        r = json.loads(line[6:])
        event = r["event"]
        profile = profile or r["profile"]
        assert profile == r["profile"] and not completed
        if event == "CAPTURE":
            endpoint = r["uuid"]
        elif event == "SAMPLED":
            assert seed and build
            current = dict(job=job, profile=profile, build=build, step=len(results) + 1, old=previous, new=endpoint, seed_cold=seed["probes"][4], sample_seconds=round(r["seconds"], 9), methods={}, discovery=[])
            results.append(current)
            previous = endpoint
            verified = {}
        elif event == "MEASURE":
            assert r["rc"] == 0
            measure = r
        elif event == "PUBLISHED":
            mode = r["mode"]
            assert measure["mode"] == mode and r["uuid"] == endpoint
            if mode == "seed":
                assert seed is None
                seed, previous = r, endpoint
                continue
            summary = r["summary"]
            if control is not None:
                assert mode == "hybrid" and r["probes"][4] == 0
                control["tree"] = r["tree"]
                continue
            assert mode not in current["methods"]
            for key, value in dict(tree=r["tree"], files=summary["total_files_processed"], logical=summary["total_bytes_processed"]).items():
                assert current.setdefault(key, value) == value
            current["methods"][mode] = dict(cli_seconds=measure["seconds"], cpu_seconds=round(measure["user"] + measure["system"], 3), peak_rss=measure["peak_rss"], sampled_io=measure["sampled_io"], probe=r["probes"])
        elif event == "CHECKED":
            assert r["tree"] == current["tree"] and r["mode"] not in verified
            verified[r["mode"]] = True
            assert current.setdefault("verified_per_method", r["samples"]) == r["samples"]
        elif event == "FAULT_START":
            control = {"omitted_pids": r["omitted_pids"]}
        elif event == "FAULT_RESULT":
            assert r["equal_tree"] == (control["tree"] == current["tree"]) == (r["stationary_stale"] == 0)
            control.update(stale=r["stationary_stale"], tested=r["tested"])
            current["omission_control"] = control
        elif event == "WITNESSES":
            assert r["historical_and_silent"] == [71, 26]
            current["historical_and_silent"] = r["historical_and_silent"]
        if event == "TRANSITION_VERIFIED" or (event == "COMPLETE" and "transitions" not in r):
            assert verified.keys() == current["methods"].keys()
            assert {m: x["probe"] for m, x in current["methods"].items()} == r["probes"]
            assert r.get("tree", current["tree"]) == current["tree"]
            if "counts" in r:
                current["counts"] = r["counts"]
            current["witnesses"], evidence = evidence, []
            current["hybrid_seconds"] = round(current["methods"]["hybrid"]["cli_seconds"] + current["sample_seconds"], 6)
            current["indexed_seconds"] = current["methods"]["indexed"]["cli_seconds"]
            check(current)
        if event == "COMPLETE":
            assert len(results) == r.get("transitions", 1)
            completed = True
    assert completed and results
    if profile == "negative":
        assert control and "stale" in control
    return results


if __name__ == "__main__":
    if not __debug__:
        raise SystemExit("Enable Python assertions")
    if sys.argv[1] == "check":
        for line in sys.stdin:
            check(json.loads(line))
    else:
        for row in reduce_log(int(sys.argv[1]), sys.stdin):
            print(json.dumps(row, ensure_ascii=False, separators=(",", ":")))
