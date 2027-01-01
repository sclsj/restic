"""Advance independent repository and cache clones through successive snapshot pairs."""

import json
import shutil

import extended
import policy
import rolling_cases
import writers


def run(d):
    fixture = {"rolling": rolling_cases.Rolling, "extended": extended.make, "policy": policy.Policy}[d.variant](d.src)
    steps = getattr(fixture, "steps", 3)
    try:
        fixture.seed()
        d.cold_tree()
        d.cli("init")
        cursor, uuid = writers.cursor(d.src)
        a = d.capture()
        previous = d.pin(a)
        seed, counters = d.backup("seed", a)
        assert counters[4] >= d.cold_files
        d.working.rename(d.base)
        last = {}
        for mode in ("hybrid", "indexed", "forced"):
            shutil.copytree(d.base, d.state / mode, copy_function=d.clone)
            last[mode] = seed
        for step in range(1, steps + 1):
            d.emit("TRANSITION", step=step)
            fixture.change(step)
            # This becomes the next delta's start marker. Keep the older boundary for the current delta.
            if d.variant == "rolling":
                next_cursor = writers.next_cursor(d.src, cursor, uuid)
            else:
                next_cursor, next_uuid = writers.cursor(d.src)
                assert uuid == next_uuid and cursor < next_cursor
            before, t1 = d.sample(fixture)
            b = d.capture()
            after, t2 = d.sample(fixture)
            frozen = d.pin(b)
            d.emit("SAMPLED", step=step, seconds=t1 + t2, before=len(before), after=len(after))
            (d.state / "evidence.json").write_text(json.dumps(dict(Old=a[1], New=b[1], Root=str(d.src), Cursor=cursor, Volume=uuid, Before=before, After=after)))
            probes = {}
            for mode in ("hybrid", "indexed", "forced") if step % 2 else ("indexed", "hybrid", "forced"):
                (d.state / mode).rename(d.working)
                row, probes[mode] = d.backup(mode, b, last[mode])
                d.verify(mode, row, frozen, None)
                last[mode] = row
                d.working.rename(d.state / mode)
                (d.report / (mode + ".log")).rename(d.report / f"{step}-{mode}.log")
            counts = fixture.validate(step, previous, frozen)
            assert len({r["tree"] for r in last.values()}) == 1
            d.check_probes(probes)
            d.emit("TRANSITION_VERIFIED", step=step, tree=last["forced"]["tree"], counts=counts, probes=probes)
            d.unpin(a[1])
            a, previous, cursor = b, frozen, next_cursor
        d.emit("COMPLETE", transitions=steps)
    finally:
        fixture.close()
