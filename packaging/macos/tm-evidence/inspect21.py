"""Read-only, address-pinned analysis of 21G651. Does not load the target images."""

import hashlib
import sys

if not __debug__:
    sys.exit("Checks required")
import struct as s
import re

maps = []
base = "/System/Library/dyld/dyld_shared_cache_arm64e"
for i in ("", ".1"):
    f = open(base + i, "rb")
    h = f.read(512)
    offset, count = s.unpack_from("<II", h, 16)
    f.seek(offset)
    for j in range(count):
        va, size, fo, _, _ = s.unpack("<QQQII", f.read(32))
        maps.append((va, size, fo, f))


def read(addr, size):
    for start, n, o, f in maps:
        if start <= addr < start + n:
            f.seek(o + addr - start)
            return f.read(size)
    raise ValueError(hex(addr))


def cmds(addr):
    d = read(addr, 32768)
    n = s.unpack_from("<I", d, 16)[0]
    off = 32
    for i in range(n):
        k, l = s.unpack_from("<II", d, off)
        yield k, d[off : off + l]
        off += l


def fileoff(addr, offset):
    for k, cmd in cmds(addr):
        if k == 0x19:
            va, size, fo, sz = s.unpack_from("<QQQQ", cmd, 24)
            if fo <= offset < fo + sz:
                return va + offset - fo
    raise ValueError(hex(offset))


tm = 0x19492B000


def syms(addr):
    for k, cmd in cmds(addr):
        if k != 2:
            continue
        off, n, so, _ = s.unpack_from("<IIII", cmd, 8)
        names = fileoff(addr, so)
        for pos, ty, sec, desc, value in s.iter_unpack(
            "<IBBHQ", read(fileoff(addr, off), n * 16)
        ):
            yield value, read(names + pos, 160).split(b"\0")[0].decode(errors="replace")


assert (
    hashlib.sha256(read(tm, 0x8C000)).hexdigest()
    == "934858630017609f3e0b57e288d8c320694a2e9ed857a36a0c13ed1bbf566b3f"
)
sym = dict(syms(tm))


def branch(pc, w):
    i = w & 0x3FFFFFF
    return pc + 4 * (i - (1 << 26) if i >> 25 else i)


def insns(a, b):
    for pc in range(a, b, 4):
        (w,) = s.unpack("<I", read(pc, 4))
        yield pc, w


def stubs(addr):
    names = list(syms(addr))
    for k, cmd in cmds(addr):
        if k == 11:
            off, n = s.unpack_from("<II", cmd, 56)
            indirect = s.unpack("<%dI" % n, read(fileoff(addr, off), 4 * n))
    for k, cmd in cmds(addr):
        if k != 25:
            continue
        for pos in range(72, len(cmd), 80):
            start, sz = s.unpack_from("<QQ", cmd, pos + 32)
            flags, base, step = s.unpack_from("<III", cmd, pos + 64)
            if flags & 255 != 8:
                continue
            for j in range(sz // step):
                idx = indirect[base + j]
                if idx < len(names):
                    yield start + j * step, names[idx][1]


sym.update(stubs(tm))
for pc, word in insns(0x194990940, 0x194990E44):
    if pc in sym:
        print(hex(pc), sym[pc])
    if word >> 26 == 37:
        target = branch(pc, word)
        name = sym.get(target, "")
        if name.startswith(("_fs", "_TM")):
            print(hex(pc), "bl", hex(target), name)
    elif (word & 0x7F800000) in (0x52800000, 0x72800000):
        print(hex(pc), hex(word), "imm16", hex((word >> 5) & 65535))
for pc in (0x194990B4C, 0x194990B50, 0x194990B8C, 0x194990DB4):
    print(hex(pc), hex(s.unpack("<I", read(pc, 4))[0]))
apfs = 0x18B73D000
symbols = dict(syms(apfs))
symbols.update(stubs(apfs))
for pc, w in insns(0x18B762BA0, 0x18B76336C):
    if w >> 26 == 37 and "IOConnect" in symbols.get(branch(pc, w), ""):
        print(hex(pc), symbols[branch(pc, w)])
import re, subprocess as sp, struct as s

b = "/System/Library/CoreServices/backupd.bundle/Contents/Resources/backupd"
data = open(b, "rb").read()
assert (
    hashlib.sha256(data).hexdigest()
    == "b6631ce925efb23ce205db95c4296ccd4269fdf5ca974bb30d68e5e6c40c46c8"
)
n = s.unpack_from(">I", data, 4)[0]
for i in range(n):
    cpu, sub, off, sz, _ = s.unpack_from(">IIIII", data, 8 + 20 * i)
    if cpu == 0x100000C:
        arm = data[off : off + sz]


def selector(addr):
    raw = s.unpack_from("<Q", arm, addr - 0x100000000)[0]
    pos = raw & 0xFFFFFFFF
    if pos > len(arm):
        return ""
    return arm[pos : pos + 160].split(b"\0")[0].decode(errors="replace")


for addr in [0x1001D4520, 0x1001D5BE8, 0x1001D5BE0, 0x1001D5CE8]:
    print(hex(addr), selector(addr))
for line in sp.check_output(
    ["otool", "-arch", "arm64e", "-tvV", b], text=True
).splitlines():
    if re.search(
        r'symbol stub for: _(TM(AllPaths|SiblingLinkPaths|PathFor)|fsctl|FSEventStream|FSEventsCopyUUID)|literal pool for: ".*(Second pass event scan|Using FSEvents for|Using APFS snapshot diffing|Deep scan required|injectFileIDsFromParentPaths|drainRawEventBuffer|logUnexpectedInodeChangeDates|inaccessible protected file)',
        line,
    ):
        print(line)
    m = re.match(r"([0-9a-f]+)\s+ldr\s+x\d+, #0x([0-9a-f]+)", line)
    if m:
        pc = int(m[1], 16)
        addr = pc + int(m[2], 16)
        if 0x1001D29D0 <= addr < 0x1001D5E48:
            k = selector(addr)
            if re.search(
                "allPathsFor|anyPathFor|hasMultipleHard|pathIsExcluded|addFlags:|enumerateWithBlock|start.*[Ee]vent|firmLink|cloneAndDelta|snapshotDiff|useFileEvents|[Aa]ttributeModificationDate|collectEventsForSources|initForMountpoint:|rootDeviceToBackUp|referenceLocalSnapshot|stableLocalSnapshot|eventID|snapshotXID|isAPFS|FSEventsUUID|[Ff]ileIDEventBuffer",
                k,
            ):
                print(hex(pc), k)
