"""Summarize one hosted source-only job from stdin. Never retain payload bytes."""
import json
import re
import sys


def reduce_log(lines):
    out = {"metrics": {}, "workers": [], "evidence": []}
    prefixes = ("VISIBILITY ", "VISIBILITY_FAILURES ", "SCALE ", "SCALE_MISS ", "FROZEN ",
                "SCALE_FAILURES ", "SPACE_DELTA ", "CAPTURE ", "PREPARE ", "HEADER ",
                "COUNTS ", "CHECKSUM ", "DECODE ", "RANGES ",
                "CATEGORIES ", "ID_MISMATCH ", "RESOLVE ", "COVERAGE ", "DIAGNOSTIC_ONLY ",
                "MOVED_DIR ", "OLD_NAME ", "MANIFEST ", "WITNESS ", "OWNER ", "OWNER_TOTAL ",
                "SIZES ", "PROFILE ", "FREE ", "SEED_SPACE ", "EDIT_SPACE ", "CENSUS ",
                "NATIVE_CONTROL ", "FORCED_RANGE_AUDIT ", "PAYLOAD ", "STREAM ", "UNSUPPORTED ")
    probes = ("map-", "flush-write-held", "sqlite/", "control-gap", "clone-",
              "sparse-punch", "hardlink-write")
    for original in lines:
        line = re.sub(r"^\S+Z ", "", original.rstrip())
        if line.startswith("BuildVersion:"):
            out["build"] = line.split()[-1]
        elif line.startswith("MEASURE "):
            obs = json.loads(line[8:])
            name = obs.pop("label")
            if name in out["metrics"] and name == "range-replay":
                name += "-baseline"
            assert name not in out["metrics"]
            out["metrics"][name] = obs
        elif line.startswith("PROCESS "):
            scenario, action, seconds, space = line[8:].split(" ", 3)
            out["workers"].append(dict(scenario=scenario, action=action, seconds=float(seconds), space=space))
        elif line.startswith(prefixes) or (line.startswith("PATCH ") and
                (line.endswith("ok False") or any(t in line for t in probes))):
            out["evidence"].append(line)
    assert out.get("build") and out["evidence"]
    return out


if __name__ == "__main__":
    print(json.dumps(reduce_log(sys.stdin), sort_keys=True, indent=2))
