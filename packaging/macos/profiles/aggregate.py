"""Convert the optional anonymous 77-column directory table into two histograms.

Only multiplicities, depths, child counts, link counts and operation totals
leave this reducer. No directory IDs, parent relationships, paths, sizes,
times, event IDs or volume identifiers are exported. Not needed in CI.
"""
from array import array
from collections import Counter, defaultdict
import gzip
from pathlib import Path
import sys

def rows():
    with gzip.open(sys.argv[1], "rb") as stream:
        for line in stream:
            if line[:1] not in (b"H", b"E", b"X"):
                yield line.split()

# The scanner assigned parents lower IDs and emitted parents before children.
# Keep only the active portion of each view in memory.
def aggregate(which):
    old, new = 1 << which, 2 << which
    a, b, op = 7 + which*14, 21 + which*14, 49 + which*14
    parents = array("I")
    flags = bytearray()
    active = set()
    for row in rows():
        i, parent, _, _, mask, changed, failed = map(int, row[:7])
        if i >= len(parents):
            n = i + 1 - len(parents)
            parents.extend(array("I", [0])*n)
            flags.extend(bytes(n))
        mask &= old | new
        if not mask:
            continue
        if flags[parent]&1 or failed & (old|new) or (mask == old and flags[parent]&4) or (mask == new and flags[parent]&2):
            flags[i] = 1
            continue
        parents[i] = parent
        flags[i] = 2*bool(int(row[a+12])) + 4*bool(int(row[b+12]))
        if changed & old or mask != old|new or any(x != b"0" for x in row[op:op+9]):
            while i not in active:
                active.add(i)
                i = parents[i]
    # Synthesize a different tree by matching child slots at each depth.
    # Distinguish removed/created/persistent and candidate-bearing children.
    children = defaultdict(lambda: [0]*5)
    states = {}
    for row in rows():
        i = int(row[0])
        if i not in active:
            continue
        parent, depth, _, presence = map(int, row[1:5])
        presence = (presence >> which) & 3
        add, remove, replace, grow, shrink, same, ctime, extra = map(int, row[op:op+8])
        assert extra == 0
        edited = add + replace + grow + shrink + same + ctime
        slot = (0 if presence == 1 else 1 if presence == 2 else 3) + bool(edited)
        if i:
            children[parent][slot] += 1
        states[i] = (depth, slot, int(row[b+2]), int(row[b]), int(row[op+12]),
                     add, remove, replace, grow, shrink, same, ctime, int(row[b+3])+int(row[b+4]))
    hist = Counter()
    for i, (depth, slot, dirs, *counts) in states.items():
        quiet = dirs - sum(children[i][1:])
        assert quiet >= 0
        hist[depth, slot, *children[i], quiet, *counts] += 1
    dest = Path(__file__).parent / ("short.tsv", "long.tsv")[which]
    with dest.open("w") as f:
        print("count depth slot gone new newEdited kept keptEdited quiet files linked added removed replaced grew shrank same ctime other".replace(" ", "\t"), file=f)
        for fields, n in sorted(hist.items()):
            print(n, *fields, sep="\t", file=f)
    print(dest.name, len(hist), "shapes", len(active), "active directories")

if __name__ == "__main__":
    aggregate(0)
    aggregate(1)
