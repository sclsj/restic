"""Generate the quiet forest of the measured profiles on a disposable Mac.

These are anonymous marginal histograms. No source path, inode or original
parent/child relationship is needed. The active tree supplies the attachment
points. Coarse exposure is a separate constraint from precise exposure.
"""
from array import array
from collections import Counter, defaultdict
import os
import random
import sys

# Inclusive file and child fanout bins from all directories minus the
# endpoint-listed directories. Zero bins are handled by the exact directory
# and file-bearing totals. Cap the last open-ended file bin below the active
# outlier. The long histogram lacks 17 directories, counted as empty here.
FILES = (1, 2, 5, 10, 20, 50, 100, 250, 500, 1000, 5000, 10000, 100000, 140000)
SHORT = (458831, 163582, 202243, 118090, 49296, 42460, 11140, 5657, 2115,
         807, 427, 34, 15, 1)
LONG = (429004, 160660, 198831, 116397, 48324, 41874, 10968, 5527, 1853,
        789, 399, 29, 15, 1)
SUBDIRS = FILES[:12]
SHORT_CHILDREN = (231292, 70175, 46557, 12924, 5780, 7439, 1228, 496, 157, 36, 47, 0)
LONG_CHILDREN = (216193, 69028, 45411, 12467, 5639, 7249, 1170, 449, 133, 27, 38, 0)
# Regular file counts by parent depth after subtracting the active rows.
SHORT_DEPTH = (0, 476, 336, 25460, 103843, 359772, 454907, 848314, 1034741,
               1292538, 1061305, 870461, 950309, 726135, 279023, 198483,
               91821, 58527, 47551, 42046, 198528, 43122, 19478, 52520,
               89283, 24710, 12328, 405, 944, 149, 373, 32, 33, 4, 9)
LONG_DEPTH = (0, 466, 180, 9247, 99342, 336391, 446534, 838910, 1011272,
              1280369, 1041006, 781373, 912221, 705816, 271878, 168508,
              89604, 53055, 44901, 40109, 198099, 42910, 19318, 52336,
              89223, 24631, 12212, 343, 942, 116, 371, 23, 33, 4, 9)


def apportion(total, weights):
    """Cumulative rounding preserves the total even in a long, sparse tail."""
    mass = sum(weights)
    assert total >= 0 and mass > 0
    result = []
    have = cumulative = 0
    for weight in weights:
        cumulative += weight
        n = round(total*cumulative/mass)
        result.append(n-have)
        have = n
    return result


def widths_by_depth(rng, upper, counts, targets):
    """Interpolate within each bin, preserving both counts and width sum.

    Place wide rows first. Unit rows fill the remaining mass at every level.
    Smaller file parents are more frequent deep in the measured trees.
    """
    left = list(targets)
    rows = [array("I") for _ in targets]
    bins = list(zip([1]+[n+1 for n in upper[:-1]], upper, counts))
    low = sum(n*lo for lo, _, n in bins)
    span = sum(n*(hi-lo) for lo, hi, n in bins)
    ratio = (sum(left)-low)/span
    assert 0 <= ratio <= 1, (upper, counts, sum(left), low, span)
    spread = min(ratio, 1-ratio)
    carry = 0.0
    for lo, hi, count in reversed(bins[1:]):
        if not count:
            continue
        weights = left
        if upper == FILES and lo > 2:
            weights = [v * (1 if d < 14 else .30 if d < 20 else .12)
                       for d, v in enumerate(left)]
        for i, depth in enumerate(rng.choices(range(len(left)), weights=weights, k=count)):
            # A symmetric ramp spreads widths between the bin bounds.
            fraction = ratio + spread*((2*i+1)/count-1)
            carry += fraction*(hi-lo)
            extra = round(carry)
            carry -= extra
            width = lo + extra
            if left[depth] < width:
                depth = max(range(len(left)), key=left.__getitem__)
            assert lo <= width <= hi and left[depth] >= width
            rows[depth].append(width)
            left[depth] -= width
    assert sum(left) == counts[0]
    for depth, n in enumerate(left):
        rows[depth].extend(array("I", [1])*n)
        rng.shuffle(rows[depth])
    return rows


def plan(rng, roots, depth_hist, files, dirs, file_bins, child_bins):
    """Build a forest breadth-first. Keep only per-directory integer counts."""
    initial = [len(roots[d]) for d in range(len(depth_hist))]
    first = next(d for d, n in enumerate(initial) if n)
    # A coarse group may have no attachment point at some shallow depths.
    # Push unreachable file mass down to the first available levels.
    targets = apportion(files, depth_hist)
    for d in range(first+1):
        keep = min(targets[d], initial[d])
        targets[d+1] += targets[d]-keep
        targets[d] = keep
    widths = widths_by_depth(rng, FILES, file_bins, targets)

    # The remaining directories include leaves with no regular files and
    # intermediate nodes. Use about 47% fileless parents among branches.
    sizes = [max(n, len(w)) for n, w in zip(initial, widths)]
    weights = [0 if d <= first else n + 2*len(widths[d+1]) if d+1 < len(widths) else n
               for d, n in enumerate(sizes)]
    for d, extra in enumerate(apportion(dirs-sum(sizes), weights)):
        sizes[d] += extra
    edges = [n-r for n, r in zip(sizes, initial)]
    assert edges[first] == 0 and sum(edges) == dirs-sum(initial)
    # Preserve child fanouts where possible. Fold any excess branches into
    # the available parents at a depth, without losing a child directory.
    fanouts = widths_by_depth(rng, SUBDIRS, child_bins, edges[1:]+[0])
    for d, (w, c, n) in enumerate(zip(widths, fanouts, sizes)):
        if len(c) > n:
            assert n > 0
            for i in range(n, len(c)):
                c[i % n] += c[i]
            del c[n:]
        # Move some file-bearing rows onto interior nodes, leaving a mix
        # of fileless branches, populated branches and empty leaves.
        empty = n-len(w)
        front = min(empty, max(len(c)-len(w), round(.47*len(c))))
        widths[d] = array("I", [0])*front + w + array("I", [0])*(empty-front)
        assert len(widths[d]) == n
    return widths, fanouts


def background(short, roots, create, check, active_bearing, coarse_files):
    """Populate existing (relative path, recursively marked) quiet roots.

    create(path, links=1) writes one payload and records the final link
    count. Further names in a link group are actual APFS hard links.
    """
    if sys.platform != "darwin" or os.getenv("GITHUB_ACTIONS") != "true" or not __debug__:
        raise SystemExit("requires disposable macOS CI with assertions enabled")
    rng = random.Random(22026)
    files = (9065282-177316) if short else (9268755-697003)
    dirs = (1315257-254) if short else (1361006-105692)
    bearing = (1054903 if short else 1100159)-active_bearing
    linked = (372213-49255) if short else (368880-50126)
    syms = (312804-438) if short else (336828-40026)
    coarse_dirs = (569311-254) if short else (1039109-105692)
    coarse_linked = (290465-49255) if short else (352228-50126)
    coarse_syms = (46730-438) if short else (119366-40026)
    bins = SHORT if short else LONG
    branches = SHORT_CHILDREN if short else LONG_CHILDREN
    depth_hist = SHORT_DEPTH if short else LONG_DEPTH
    assert sum(depth_hist) == files and sum(bins) == bearing
    assert len(roots) == (26868 if short else 48119)
    forest = [defaultdict(list), defaultdict(list)]
    for path, deep in roots:
        assert path.startswith("src/") and 0 < path.count("/") < len(depth_hist)
        forest[bool(deep)][path.count("/")].append(path)
    deep_roots = sum(map(len, forest[1].values()))
    assert 0 < deep_roots < len(roots)
    # Split larger file bins by file exposure, and balance one-file parents
    # to keep bearing directory counts proportional to group size.
    hot_files = [round(n*coarse_files/files) for n in bins]
    hot_files[0] += round(bearing*coarse_dirs/dirs)-sum(hot_files)
    hot_dirs = [round(n*(coarse_dirs-deep_roots)/(dirs-len(roots))) for n in branches]
    file_depths = Counter()
    dir_depths = Counter()
    group_totals = []
    max_width = max_children = 0
    next_check = 50000
    created = 0
    # Check both layouts before committing the runner to millions of writes.
    plans = []
    for deep in (True, False):
        def share(total, hot):
            return hot if deep else total-hot

        nfiles, ndirs = share(files, coarse_files), share(dirs, coarse_dirs)
        nlinks, nsyms = share(linked, coarse_linked), share(syms, coarse_syms)
        fb = [share(n, hot) for n, hot in zip(bins, hot_files)]
        cb = [share(n, hot) for n, hot in zip(branches, hot_dirs)]
        assert min(fb+cb) >= 0 and nlinks != 1
        widths, children = plan(rng, forest[deep], depth_hist, nfiles, ndirs, fb, cb)
        plans.append((deep, nfiles, ndirs, nlinks, nsyms, sum(fb), widths, children))
    for deep, nfiles, ndirs, nlinks, nsyms, nbearing, widths, children in plans:
        done = listed = populated = aliases = others = 0
        following = []
        link_to = None
        remaining = 0
        for d, (rows, counts) in enumerate(zip(widths, children)):
            level, following = following, []
            level.extend(forest[deep].pop(d))
            assert len(level) == len(rows)
            rng.shuffle(level)
            for i, (p, width) in enumerate(zip(level, rows)):
                listed += 1
                populated += bool(width)
                count = counts[i] if i < len(counts) else 0
                max_width = max(max_width, width)
                max_children = max(max_children, count)
                for j in range(count):
                    child = f"{p}/cold{j:05d}"
                    os.mkdir(child)
                    following.append(child)
                if listed*nsyms >= (others+1)*ndirs:
                    os.symlink("synthetic-target", p+"/other")
                    others += 1
                for j in range(width):
                    name = f"{p}/f{j:06d}"
                    # Bursts keep most pairs local and bound live state to
                    # a single pathname. No file stat or global inode table.
                    if remaining:
                        os.link(link_to, name)
                        remaining -= 1
                        aliases += 1
                    elif aliases < nlinks and (done % 1024 < 64 or nfiles-done <= nlinks-aliases):
                        remaining = 2 if nlinks-aliases == 3 else 1
                        create(name, links=remaining+1)
                        link_to = name
                        aliases += 1
                    else:
                        create(name)
                    done += 1
                    if created+done >= next_check:
                        check()
                        next_check += 50000
            file_depths[d] += sum(rows)
            dir_depths[d] += len(rows)
        assert not following and not forest[deep] and remaining == 0
        assert (done, listed, populated, aliases, others) == (nfiles, ndirs, nbearing, nlinks, nsyms)
        group_totals.append(done)
        created += done
    assert sum(file_depths.values()) == files and sum(dir_depths.values()) == dirs
    assert group_totals == [coarse_files, files-coarse_files]
    check()
    return dict(files=files, directories=dirs, bearing=bearing, linked=linked, symlinks=syms,
                coarse_files=coarse_files, coarse_dirs=coarse_dirs,
                file_depths=dict(file_depths), dir_depths=dict(dir_depths),
                max_width=max_width, max_children=max_children)
