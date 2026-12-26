"""Use only the existing anonymous active-directory and size histograms."""
import hashlib
import os
import random
import shutil
import time
from collections import namedtuple
from pathlib import Path


def make(profile, scripts, source):
    from payload import Payload, GiB
    assert Path.cwd() == source and source.is_mount() and source.name=="DeltaLabSource"
    assert profile in ("short","long","short-tiny","long-tiny")
    short = profile.startswith("short")
    sized = not profile.endswith("-tiny")
    histogram = scripts/("short.tsv" if short else "long.tsv")
    # Keep run.py's shape assertions, path generation, link construction and edits.
    # Suppress its separate CLI campaign. Only quiet branches use placeholders.
    s = (scripts/"run.py").read_text()
    code = s[s.index("def reconstruct():"):s.index("def validate():")]
    def adapt(old,new):
        nonlocal code
        assert code.count(old) == 1, old
        code = code.replace(old,new)
    adapt("if large:\n        payload.create", "if sized and op != 'unchanged':\n        payload.create")
    adapt("if large:\n            create(ref", "if sized and op != 'unchanged':\n            create(ref")
    # In sized mode mutate uses the original payload edit path for active files.
    # Preserve the single logical change for each pair of short edited links.
    adapt("if short and not large and (path==wide[0])", "if short and not sized and (path==wide[0])")
    adapt("if large:\n                edits += 1", "if sized:\n                edits += 1")
    adapt("elif large:\n                if not (short", "elif sized:\n                if not (short")
    def check():
        assert shutil.disk_usage(source).free > 4*GiB, "low space"
    check()
    payload = Payload(short, (42 if not short else 8)*GiB)
    state = dict(globals(), variant=profile, linked=True, short=short, large=False,
                 histogram=histogram, scale="control", payload=payload, sized=sized)
    exec(compile(code,"profiles/run.py (fixture functions)","exec"),state)
    def seed():
        state["seed"]()
    def edit():
        state["mutate"](False,check)
        if short and not sized:
            state["mutate"](True,check)
        if sized:
            stats = payload.stats()
            assert not stats["pending_edits"]
            for key,count in state["ops"].items():
                assert payload.singles[key]+payload.aliases[key]==count
            assert sum(stats["logical_after"][k] for k in state["ops"] if k!="removed") == (
                2065558496 if short else 68860177025)
            print("SIZES",stats)
    return seed,edit
