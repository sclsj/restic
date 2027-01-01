"""Omit the parent from two genuine samples, keeping all child processes and both filesystem signals."""

import json
import shutil

import writers


def sample(d, fixture):
    assert len(fixture.pids) == 32
    return sorted(writers.sample(fixture.pids, d.src))


def check(d, before, after, b, seed, old, frozen, reference):
    d.emit("FAULT_START", omitted_pids=1)
    path = d.state / "evidence.json"
    evidence = json.loads(path.read_text())
    assert set(before) < set(evidence["Before"]) and set(after) < set(evidence["After"])
    evidence.update(Before=before, After=after)
    path.write_text(json.dumps(evidence))
    shutil.copytree(d.base, d.working, copy_function=d.clone)
    (d.report / "hybrid.log").rename(d.report / "complete-samples.log")
    row, probes = d.backup("hybrid", b, seed)
    assert probes[4] == 0
    out = d.state / "fault-restore"
    d.cli("restore", row["id"], "--target", out, "--verify")
    d.cli("check")
    restored = out / d.src.relative_to("/")
    stale = 0
    for i in range(120):
        name = f"stationary/{i}/leaf/data"
        x, y, got = [(directory / name).read_bytes() for directory in (old, frozen, restored)]
        assert x != y and got in (x, y)
        stale += got == x
    assert (row["tree"] == reference) == (stale == 0)
    d.emit("FAULT_RESULT", stationary_stale=stale, tested=120, equal_tree=row["tree"] == reference)
