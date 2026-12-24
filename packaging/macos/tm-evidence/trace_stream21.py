"""Read-only verification of Monterey 21G651 replication call sites. No ASR or IOKit calls."""
import hashlib
from pathlib import Path
import re
import struct
import subprocess

if not __debug__:
    raise SystemExit("Enable assertions")

# Reuse the existing cache reader and indirect symbol resolver. Its diagnostic
# output also records the Time Machine path for comparison.
from inspect21 import branch, read, stubs, syms

asr = Path("/usr/sbin/asr")
kext = Path("/System/Library/Extensions/apfs.kext/Contents/MacOS/apfs")
driver = kext.read_bytes()
assert hashlib.sha256(driver).hexdigest() == "3d354dbda0f555eed1dfecd1d8764f6c170e57bcede7c86d7ca9cb4078373923"
assert hashlib.sha256(asr.read_bytes()).hexdigest() == "8177ce19fd6943e086cb1932b6b299580b56e7e905e452f61ee5a63f820fd5cd"
framework = 0x18B73D000
assert hashlib.sha256(read(framework, 0x67000)).hexdigest() == "262379be5280ee53018bd9bb6798b5f89a7ca47b06d16077f1220c46360c2a93"
print("ASR AND APFS REPLICATION 21G651")
for line in subprocess.check_output(["otool", "-arch", "arm64e", "-tvV", asr], text=True).splitlines():
    if "symbol stub for: _APFSStream" in line:
        print(line)

symbols = dict(syms(framework))
symbols.update(stubs(framework))
assert driver[:4] == bytes.fromhex("cafebabe")
count = struct.unpack_from(">I", driver, 4)[0]
slices = [struct.unpack_from(">IIIII", driver, 8+i*20) for i in range(count)]
(_, _, offset, size, _), = [v for v in slices if v[0] == 0x100000c]
data = driver[offset:offset+size]
# On this specific image the relevant DATA_CONST address equals its slice offset.
# externalMethod uses uc_methods + selector * 24 at 0x712e8..0x712f4.
for entry, pc, mov, handler in (
    (0x18b762ba0, 0x18b762dac, 0x18b762da4, 0x74b24),
    (0x18b762e38, 0x18b763098, 0x18b763090, 0x7494c),
    (0x18b7632e0, 0x18b763310, 0x18b7632fc, 0x73ac8),
):
    word = struct.unpack("<I", read(pc, 4))[0]
    assert word >> 26 == 37 and symbols[branch(pc, word)] == "_IOConnectCallStructMethod"
    set_selector = struct.unpack("<I", read(mov, 4))[0]
    assert (set_selector & 0xffe0001f) == 0x52800001  # movz w1, #imm
    index = (set_selector >> 5) & 65535
    slot = 0x188fd0 + index*24
    ptr = struct.unpack_from("<Q", data, slot)[0]
    assert ptr & 0xffffffff == handler
    print(symbols[entry], hex(pc), "selector", index, "slot", hex(slot), "handler", hex(handler))

# Distinguish creation options from stream consumers on this cache version.
from inspect21 import insns
def target_at(pc):
    word, = struct.unpack("<I", read(pc, 4))
    assert word >> 26 == 37
    return symbols[branch(pc, word)]

for site, expected in [(0x18b762ce8, "read.alignment"), (0x18b762d20, "embed.crc")]:
    adrp, add = struct.unpack("<II", read(site, 8))
    assert adrp & 0x9f00001f == 0x90000001 and add & 0xffc003ff == 0x91000021
    pages = (adrp >> 29 & 3) | (adrp >> 5 & 0x7ffff) << 2
    cf = (site & ~4095) + ((pages ^ 0x100000) - 0x100000)*4096 + (add >> 10 & 4095)
    pointer, length = struct.unpack("<QQ", read(cf+16, 16))
    name = read(pointer & 0xfffffffff, length).decode()
    assert name == "com.apple.apfs.stream.create." + expected
    assert target_at(site+12) == "_CFDictionaryGetValue"
    print("OPTION", hex(site), name)
progress = list(insns(0x18b7631ec, 0x18b7632e0))
assert not any(w >> 26 == 37 for pc,w in progress)
assert dict(progress)[0x18b76322c] == 0x1e611800  # fdiv d0, d0, d1
assert dict(progress)[0x18b7632c8] == 0xfd000020  # str d0, [x1]
print("PROGRESS", "local percentage calculation")
for pc, expected in [(0x18b763ad8,"_CC_SHA512_Init"), (0x18b763c4c,"_delta_canonicalize"),
                     (0x18b763e24,"_CC_SHA512_Update"), (0x18b763fcc,"_CC_SHA512_Final")]:
    assert target_at(pc) == expected
    print("FINGERPRINT", hex(pc), expected)
assert struct.unpack("<II",read(0x18b763c2c,8)) == (0x90000010, 0x9136b210)
assert symbols[0x18b763000+3500] == "__APFSStreamFingerprintCallback"

# Show the actual instruction windows, including branch direction and data loads.
states = {i+2: 0x4e974+d for i, d in enumerate(struct.unpack_from("<8i", data, 0x501f8))}
assert states[3] == 0x4e980 and states[4] == 0x4ea7c
print("STATES", {k:hex(v) for k,v in states.items()})
ranges = [
    (0x4e948,0x4e97c), (0x4e9c4,0x4e9cc), (0x4ea7c,0x4eaa4),
    (0x4eae0,0x4eae8), (0x4fb6c,0x4fb78), (0x4fd80,0x4fd84),
    (0x4e494,0x4e494), (0x4e5ac,0x4e5ac), (0x4f550,0x4f588),
    (0x13080c,0x130814), (0x1308b8,0x1308b8), (0x144154,0x144190),
    (0x5114c,0x5114c), (0x51240,0x51240),
    (0x712e8,0x712f4), (0x74a50,0x74a50), (0x74c68,0x74c84), (0x74d44,0x74d44),
    (0x4e804,0x4e828), (0x4f1f4,0x4f228), (0x4f358,0x4f380),
    (0x4f3d4,0x4f424), (0x4f468,0x4f488), (0x4f5b4,0x4f5e4),
    (0x4f520,0x4f54c), (0x4f694,0x4f6b0), (0x4ee00,0x4ee6c),
    (0x4ef34,0x4ef74), (0x4f064,0x4f080), (0x4f0bc,0x4f108),
    (0x4f15c,0x4f160), (0x503b0,0x50418), (0x50470,0x5048c),
    (0x505c8,0x50610), (0x50614,0x50638), (0x506dc,0x50700),
    (0x4d5f4,0x4d610), (0x4d870,0x4d880), (0x4dac0,0x4dad4),
]
cmd = ["/Library/Developer/CommandLineTools/usr/bin/llvm-objdump", "--macho",
       "--arch=arm64e", "--disassemble", kext]
seen = set()
with subprocess.Popen(cmd, stdout=subprocess.PIPE, text=True) as proc:
    for line in proc.stdout:
        match = re.match(r"\s*([a-f0-9]+):\s+", line)
        if not match:
            continue
        addr = int(match[1], 16)
        if any(lo <= addr <= hi for lo, hi in ranges):
            print(line.strip())
            seen.add(addr)
    assert proc.wait() == 0
assert all(lo in seen and hi in seen for lo, hi in ranges)
