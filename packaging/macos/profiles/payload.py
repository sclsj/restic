"""Synthetic APFS data for the hosted, full-sized profile tests.

Each nonempty histogram row gives the bin, path count, total endpoint
bytes, largest endpoint and (where different) total prior bytes. Removed
files use their old size. Only these aggregate measurements are inputs.
The within-bin distribution, sharing, bytes, holes and edit positions are
synthetic. All paths and cloned blocks belong to the caller's fixture.
"""
from bisect import bisect_right
from collections import Counter
import ctypes
import os
import random

MiB = 1 << 20
GiB = 1 << 30
LOW = [0, 1, 4097, 65537, MiB + 1, 16*MiB + 1, 256*MiB + 1, GiB + 1]

SHORT = {
    "unchanged": [
        (0, 104045, 0, 0), (1, 5285672, 6009720224, 4096),
        (2, 2931910, 46494594430, 65536), (3, 633149, 148787472167, 1048576),
        (4, 95822, 357808254591, 16777216), (5, 13427, 684492371081, 268103078),
        (6, 757, 362380045322, 1073610752), (7, 246, 1570121625569, 549755813888)],
    "added": [(0, 12, 0, 0), (1, 31, 33683, 4029), (2, 9, 63059, 18438)],
    "removed": [(0, 1, 0, 0), (1, 1, 1180, 1180)],
    "replaced": [
        (0, 1, 0, 0, 0), (1, 40, 39851, 2294, 38923),
        (2, 6, 108480, 37112, 145560), (3, 7, 1593665, 559601, 1593655),
        (4, 1, 2886937, 2886937, 2886937), (5, 1, 19365888, 19365888, 19054592)],
    "grew": [
        (1, 3, 2340, 1345, 1434), (2, 3, 81308, 59667, 54796),
        (3, 23, 8974553, 981267, 8415441), (4, 27, 87539304, 9763761, 84897963),
        (5, 2, 305014588, 267142233, 305013341),
        (6, 2, 1449136083, 1055924224, 1449084259)],
    "shrank": [(2, 1, 4152, 4152, 78312), (3, 2, 670728, 594277, 2708187)],
    "same": [
        (0, 22, 0, 0), (1, 11, 4500, 1397), (2, 27, 551280, 57344),
        (3, 12, 2873721, 594277), (4, 5, 13914112, 4681728),
        (5, 5, 170193512, 76125272)],
    "ctime": [(4, 1, 2506752, 2506752)],
}

LONG = {
    "unchanged": [
        (0, 102839, 0, 0), (1, 5203842, 5909540792, 4096),
        (2, 2891243, 45777936550, 65536), (3, 622659, 145815753002, 1048576),
        (4, 92508, 347551797086, 16777216), (5, 13219, 674412260324, 268103078),
        (6, 742, 356186894382, 1073610752), (7, 243, 1534199074785, 549755813888)],
    "added": [
        (0, 10302, 0, 0), (1, 147594, 200317541, 4096),
        (2, 62288, 1017205532, 65536), (3, 10179, 2226356199, 1048576),
        (4, 1883, 5288224644, 16768748), (5, 90, 5089200952, 254330864),
        (6, 4, 1164479099, 329286619)],
    "removed": [
        (0, 369, 0, 0), (1, 12232, 16466507, 4096), (2, 8131, 185249324, 65536),
        (3, 5520, 1649898135, 1048576), (4, 2472, 7706713232, 16777216),
        (5, 117, 4346466239, 191417728), (6, 3, 1351921540, 534150281)],
    "replaced": [
        (0, 536, 0, 0, 15583022), (1, 30683, 38146665, 4096, 43600927),
        (2, 17203, 300122256, 65536, 319413375),
        (3, 3337, 859045190, 1048576, 1016873935),
        (4, 479, 1529785701, 16775853, 1538268885),
        (5, 36, 2450236569, 266992141, 2430504473),
        (6, 7, 2393641592, 587618816, 2304573948)],
    "grew": [
        (1, 127, 187379, 4066, 128491), (2, 259, 5197745, 64898, 4179831),
        (3, 223, 75318452, 1040384, 56985298), (4, 173, 611469276, 15043512, 444177664),
        (5, 29, 1540807531, 165459968, 1414681349),
        (6, 6, 2645225694, 674516992, 2557871148),
        (7, 4, 37704577024, 23863230464, 36978475008)],
    "shrank": [
        (0, 1, 0, 0, 16512), (1, 26, 33073, 4096, 151606), (2, 39, 815597, 58052, 39063966),
        (3, 35, 12333873, 933888, 50424071), (4, 22, 58017080, 15031552, 115287648),
        (5, 4, 164485346, 93081600, 218402816)],
    "same": [
        (0, 204, 0, 0), (1, 1358, 1770832, 4096), (2, 2911, 56419614, 65536),
        (3, 369, 99754690, 1044650), (4, 74, 286455593, 16777216),
        (5, 15, 956594256, 187293924), (6, 2, 904010332, 563550812)],
    "ctime": [
        (0, 120, 0, 0), (1, 37369, 43607653, 4096), (2, 12306, 174327429, 65536),
        (3, 1097, 263107832, 1048576), (4, 58, 148130301, 9557516),
        (5, 8, 550768483, 124772352)],
}


def linked_sizes(short):
    # Use the measured count and mean of unchanged linked names. Neither
    # their bins nor the sizes of individual groups were measured. Reserve
    # their contribution before scattering singleton sizes across the tree.
    count, total = (372213, 40691438015) if short else (368880, 40165666802)
    linked = {}
    for k, percent, size in ((1, 52, 1024), (2, 34, 16384), (3, 12, 225280)):
        n = count * percent // 100
        linked[k] = (n, size)
        total -= n * size
    left = count - sum(n for n, _ in linked.values())
    linked[4] = (left, total // left)
    return {"unchanged": linked, "same": {1: (4, 256)}} if short else {
        "unchanged": linked, "added": {1: (2986, 1024)}}


def bins_for(op, histogram, linked):
    rows = histogram[op]
    if histogram is LONG and op == "removed":
        # Unpaired branches were withheld after binning. Use the final
        # measured deletion count and bytes, apportioning both by bin.
        n, size = 27517, 14011140252
        paths, logical = sum(x[1] for x in rows), sum(x[2] for x in rows)
        rows = [[k, round(c*n/paths), round(s*size/logical), m] for k, c, s, m in rows]
        rows[1][1] += n - sum(x[1] for x in rows)
        rows[1][2] += size - sum(x[2] for x in rows)

    bounds, bins = [], []
    start = 0
    for k, count, total, largest, *prior in rows:
        reserve, each = linked.get(op, {}).get(k, (0, 0))
        count -= reserve
        total -= reserve * each
        # Limit the largest individual zero-ID array to ~131k entries.
        # Spread the remaining bytes over the same upper bin.
        maximum = min(largest, 64*GiB)
        low = LOW[k]
        delta = prior[0] if op == "replaced" else abs(total-prior[0]) if prior else 0
        q, r = divmod(delta, count)
        if op == "grew":
            low = max(low, q + bool(r))
        avg, extra = divmod(total-maximum, max(count-1, 1))
        if count == 1:
            assert total == maximum
        else:
            assert low <= avg and avg+bool(extra) <= maximum, (op, k, count, low, avg, maximum)
        spread = max(0, min(avg-low, maximum-avg-1))
        bins.append((start, count, maximum, avg, extra, spread, q, r))
        start += count
        bounds.append(start)
    return bounds, bins


class Payload:
    """Generate only inside a disposable hosted APFS source.

    budget covers estimated 4 KiB data blocks, including later writes
    to snapshotted files. Track actual volume space separately. Clones
    share data but the filesystem still needs metadata for each inode.
    """
    def __init__(self, short: bool, budget: int):
        if os.environ.get("GITHUB_ACTIONS") != "true" or os.uname().sysname != "Darwin":
            raise RuntimeError("payload fixture requires hosted macOS")
        self.short, self.budget = short, budget
        self.linked = linked_sizes(short)
        hist = SHORT if short else LONG
        self.bins = {op: bins_for(op, hist, self.linked) for op in hist}
        self.singles, self.aliases = Counter(), Counter()
        self.before, self.after = Counter(), Counter()
        self.counts = Counter()
        self.pending = {}
        self.templates = {}
        self.rng = random.Random(9781)
        self.pad = b"synthetic data\n " * 65536
        self.clone = ctypes.CDLL(None, use_errno=True).clonefile
        self.clone.argtypes = [ctypes.c_char_p, ctypes.c_char_p, ctypes.c_int]
        self.clone.restype = ctypes.c_int
        self.spent = 0
        self.random_bytes = 0
        self.serial = 0
        self.pressure = 0
        self.adapt = None
        self.paths = 0
        self.next_probe = 10000

    def _sizes(self, op, links):
        if links > 1:
            # Scatter small and large groups across the active and quiet
            # subtrees. A triple may move a boundary by a name or two.
            layout = self.linked[op].values()
            groups = sum(count for count, _ in layout) // 2
            index = ((self.aliases[op] // 2 * 1000000007 + 11717) % groups) * 2
            self.aliases[op] += links
            for count, size in layout:
                if index < count:
                    break
                index -= count
            return size, size

        bounds, bins = self.bins[op]
        i = self.singles[op]
        self.singles[op] += 1
        # A prime larger than the population gives a permutation without
        # allocating one entry per file. Adjacent names span several bins.
        rank = (i * 1000000007 + 11717) % bounds[-1]
        start, n, high, avg, extra, spread, q, r = bins[bisect_right(bounds, rank)]
        j = rank-start
        if j == 0:
            size = high
        else:
            # Vary complementary pairs around the mean, preserving the
            # sum exactly. Recurrent sizes also bound the clone pool.
            size = avg + (j <= extra)
            if not (j == n-1 and j % 2):
                d = spread * (1 + ((j-1)//2*43 + 29) % 64) // 64
                size += d if j % 2 else -d
        diff = q + (j < r)
        if op == "replaced":
            return diff, size
        if op == "grew":
            return size-diff, size
        if op == "shrank":
            return size+diff, size
        return size, size

    def _charge(self, n):
        if self.spent + n > self.budget:
            raise RuntimeError("source data budget exhausted")
        self.spent += n

    def _write(self, f, length, unique=False):
        while length:
            n = min(length, MiB)
            # Independent of source size, bound cumulative incompressible
            # input across the baseline and edits. Other payloads retain
            # distinct, compressible tags. Clones copy existing content.
            if unique and self.random_bytes + n <= 2*GiB + 512*MiB:
                block = self.rng.randbytes(n)
                self.random_bytes += n
            else:
                block = (self.serial.to_bytes(8, "little") + self.pad[:max(0, n-8)])[:n]
            if f.write(block) != n:
                raise OSError("short fixture write")
            length -= n

    def _new(self, path, op, size):
        self.serial += 1
        cost = (size + 4095) & ~4095
        dense = size <= 65536
        if op == "unchanged":
            dense = size <= MiB
            # The APFS container's observed free space controls the next
            # batch. Shared blocks and deferred allocation make byte charges
            # alone insufficient. Prefer real content in each small file.
            if self.pressure >= 2 and size > 4096:
                dense = False
            if self.pressure >= 3:
                dense = False
            if 4096 < size <= MiB and dense:
                # A mixture of independent copies and actual APFS clones.
                # Never use an editable file as a template.
                key = size, self.serial % 4
                source = self.templates.get(key)
                divisor = 4 if size <= 65536 else 64
                if self.pressure == 1:
                    divisor *= 8
                elif self.pressure == -1:
                    divisor //= 2
                if source is None:
                    self.templates[key] = path
                elif self.rng.randrange(divisor) or self.spent + cost > self.budget - 6*GiB:
                    if self.clone(os.fsencode(source), os.fsencode(path), 0):
                        raise OSError(ctypes.get_errno(), "fixture clone failed")
                    self.counts["cloned"] += 1
                    self.counts["cloned_logical"] += size
                    return
            if self.spent + cost > self.budget - 5*GiB:
                dense = False
        elif op == "grew":
            dense = self.short or size <= MiB
        if not size:
            self.counts["empty"] += 1
            with open(path, "xb"):
                return

        with open(path, "xb", buffering=0) as f:
            if dense:
                self._charge(cost)
                self._write(f, size, op == "grew" or (self.serial % 32 == 0 and self.random_bytes < 512*MiB))
                self.counts["dense"] += 1
            else:
                # Bound source writes, retaining data at both ends of
                # large files. Use actual holes, never a zero-filled write.
                stripe = 4*MiB if op == "grew" and size > 16*MiB else 4096
                # Establish EOF before writing stripes. Do not extend a
                # short write across a large gap and assume it stayed sparse.
                f.truncate(size)
                if op == "unchanged" and self.pressure >= 2:
                    if self.pressure == 2 and self.spent + 4096 < self.budget-5*GiB:
                        self._charge(4096)
                        self._write(f, min(size,4096))
                        self.counts["head_only"] += 1
                    else:
                        self.counts["hole_only"] += 1
                elif size >= 4*stripe and self.spent + 3*stripe < self.budget - 5*GiB:
                    self._charge(2*stripe + 4096)
                    self._write(f, stripe, op == "grew")
                    f.seek(size-stripe)
                    self._write(f, stripe, op == "grew")
                else:
                    self.counts["hole_only"] += 1
                if size > MiB:
                    self.counts["sparse_allocated_over_mib"] += os.fstat(f.fileno()).st_blocks*512
                self.counts["sparse"] += 1
                self.counts["sparse_logical"] += size

    def create(self, path, op, links=1):
        self.paths += links
        if self.adapt is not None and self.paths >= self.next_probe:
            self.adapt(self)
            self.next_probe += 10000
        old, new = self._sizes(op, links)
        if op != "added":
            self.before[op] += old*links
        if op != "removed":
            self.after[op] += new*links
        if op in ("replaced", "grew", "shrank"):
            self.pending[path] = new
        self._new(path, op, new if op == "added" else old)

    def edit(self, path, op):
        if op == "replaced":
            tmp = os.fspath(path) + ".tmp"
            self._new(tmp, op, self.pending.pop(path))
            os.replace(tmp, path)
        elif op == "grew":
            length = self.pending.pop(path) - os.stat(path).st_size
            assert length > 0
            self._charge(((length + 4095) & ~4095) + 4096)
            with open(path, "ab", buffering=0) as f:
                self._write(f, length, True)
            self.counts["growth_bytes"] += length
        elif op == "shrank":
            self._charge(4096)
            os.truncate(path, self.pending.pop(path))
        elif op in ("same", "ctime"):
            st = os.stat(path)
            if op == "ctime" and (not st.st_size or self.serial % 2 == 0):
                os.chmod(path, (st.st_mode & 0o777) ^ 0o040)
                self.counts["chmod"] += 1
            else:
                if st.st_size:
                    self._charge(4096)
                    with open(path, "r+b", buffering=0) as f:
                        pos = st.st_size // 2
                        f.seek(pos)
                        byte = f.read(1)[0]
                        f.seek(pos)
                        f.write(bytes([byte ^ 255]))
                mtime = st.st_mtime_ns
                if op == "same":
                    mtime -= 2_000_000_000
                else:
                    self.counts["restored_mtime"] += 1
                os.utime(path, ns=(st.st_atime_ns, mtime))
        else:
            raise ValueError(op)
        self.serial += 1

    def stats(self):
        return dict(budget=self.budget, charged_blocks_bytes=self.spent,
                    random_bytes=self.random_bytes,
                    files=dict(self.counts), singleton_paths=dict(self.singles),
                    linked_paths=dict(self.aliases), logical_before=dict(self.before),
                    logical_after=dict(self.after), pending_edits=len(self.pending),
                    clone_templates=len(self.templates), max_unchanged=64*GiB)
