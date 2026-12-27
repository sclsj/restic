"""Inspect only the APFS library mapped in this process and installed OS tools.
No snapshot, IOConnect, fsctl, replication or raw-device operation is issued.
"""
import ctypes as C
import os
import plistlib
from pathlib import Path
import re
import struct
import subprocess as sp
import sys

assert __debug__ and sys.platform == "darwin" and os.uname().machine == "arm64"
assert os.environ["RUNNER_ENVIRONMENT"] == "github-hosted" and os.geteuid() != 0
apfs = C.CDLL("/System/Library/PrivateFrameworks/APFS.framework/Versions/A/APFS")
lib = C.CDLL(None)


class Info(C.Structure):
    _fields_ = [("file", C.c_char_p), ("base", C.c_void_p),
                ("symbol", C.c_char_p), ("entry", C.c_void_p)]


def locate(address):
    info = Info()
    if not lib.dladdr(C.c_void_p(address), C.byref(info)):
        return None
    return info


def address(name):
    return C.cast(getattr(apfs, name), C.c_void_p).value & 0xffffffffffff


start = address("APFSStreamCreatePrepare")
info = locate(start)
assert info.file.endswith(b"/APFS")
base = info.base
magic, _, _, _, ncmds, size = struct.unpack("<6I", C.string_at(base, 24))
assert magic == 0xfeedfacf and size < 1 << 20
raw = C.string_at(base+32, size)
pos = 0
segments = {}
sections = {}
export = None
for _ in range(ncmds):
    op, n = struct.unpack_from("<II", raw, pos)
    assert n >= 8 and pos+n <= size
    if op == 0x19:
        name, va, span, off, filesz, _, prot, count = struct.unpack_from("<16sQQQQiiI", raw, pos+8)
        name = name.rstrip(b"\0")
        segments[name] = (va,span,off,filesz,prot)
        for i in range(count):
            section, _, addr, width = struct.unpack_from("<16s16sQQ",raw,pos+72+i*80)
            sections[name,section.rstrip(b"\0")] = (addr,width)
    if op == 0x80000033:
        export = struct.unpack_from("<II",raw,pos+8)
    elif op == 0x80000022 and not export:
        export = struct.unpack_from("<II",raw,pos+40)
    if op == 0x1b:
        print("IMAGE",raw[pos+8:pos+24].hex())
    pos += n
slide = base - segments[b"__TEXT"][0]


def mapped(ptr,n):
    assert 0 <= n <= 64 << 20
    if not any((prot & 1) and va+slide <= ptr and ptr+n <= va+slide+span
               for va,span,_,_,prot in segments.values()):
        raise ValueError("not in this image")
    return C.string_at(ptr,n)


def sectionData(name,sect):
    addr,size = sections[name,sect]
    return mapped(addr+slide,size)


# Traverse only the length-bounded export trie. Never call candidate exports.
if export and export[1]:
    va,_,off,_,_ = segments[b"__LINKEDIT"]
    trie = mapped(va+slide+export[0]-off,export[1])
    def uleb(i):
        value=0
        for shift in range(0,64,7):
            v=trie[i]
            i+=1
            value|=(v&127)<<shift
            if not v&128:
                return value,i
        raise ValueError("uleb")
    stack=[(0,b"")]
    visited=set()
    allnames=[]
    while stack:
        i,prefix=stack.pop()
        assert i not in visited and len(prefix)<1024
        visited.add(i)
        skip,i=uleb(i)
        if skip:
            allnames.append(prefix.decode("ascii",errors="replace"))
        i+=skip
        children=trie[i]
        i+=1
        for _ in range(children):
            end=trie.index(0,i)
            label=trie[i:end]
            child,i=uleb(end+1)
            stack.append((child,prefix+label))
    print("EXPORTS",len(allnames))
    for symbol in sorted(allnames):
        if symbol.startswith(("_APFS","_kAPFS")):
            print("EXPORT",symbol)
else:
    print("NO_EXPORT_TRIE")

strings=sectionData(b"__TEXT",b"__cstring").split(b"\0")
for s in sorted(set(strings)):
    if re.search(rb"apfs\.stream\.|purge|snapshot.?diff|extent.?delta|delta.?tree|stream.?create|metadata.only|range.only|skip.payload|omit.data",s,re.I):
        print("STRING",s[:200].decode(errors="replace"))

# Direct references only. A symbol in the export trie is not execution.
# Use the next function boundary in the shared image when dladdr supplies it.
for fn in ("APFSStreamCreatePrepare","APFSStreamCreateRead","APFSStreamCreateFinish",
           "APFSPurgeExtentIteratorCreate","APFSPurgeExtentIteratorCreateWithState",
           "APFSPurgeExtentIteratorIterate","APFSContainerGetFreeExtentHistogram"):
    if not hasattr(apfs,fn):
        continue
    addr=address(fn)
    print("ENTRY",fn,hex(addr-base))
    refs=set()
    for step in range(0,3072,4):
        pc=addr+step
        fninfo=locate(pc)
        if not fninfo or (fninfo.entry and fninfo.entry>addr):
            break
        word,nxt=struct.unpack("<II",mapped(pc,8))
        if word>>26==37:
            dest=pc+(((word&0x3ffffff)^0x2000000)-0x2000000)*4
            callee=locate(dest)
            if callee and callee.symbol and callee.entry==dest:
                print("CALL",fn,hex(pc-base),callee.symbol.decode(errors="replace"))
        if word&0x9f000000!=0x90000000 or nxt&0xffc00000!=0x91000000 or word&31!=(nxt>>5)&31:
            continue
        pages=(word>>29&3)|(word>>5&0x7ffff)<<2
        target=(pc&~4095)+(((pages^0x100000)-0x100000)<<12)+(nxt>>10&4095)
        try:
            ptr,length=struct.unpack("<QQ",mapped(target+16,16))
            if 1<=length<=200:
                value=mapped(ptr&0xffffffffffff,length)
                if (b"apfs.stream" in value or b"purge" in value.lower() or (fn.startswith("APFSPurge") and value.isascii() and value.isalnum())) and value not in refs:
                    print("OPTION_REF",fn,hex(pc-base),value.decode())
                    refs.add(value)
        except ValueError:
            pass

plist=plistlib.loads(Path("/System/Library/LaunchDaemons/com.apple.backupd.plist").read_bytes())
backup=plist.get("Program") or plist.get("ProgramArguments",[""])[0]
assert backup.startswith(("/System/","/usr/")) and "backupd" in backup
print("BACKUPD",backup)
for filename in (backup,"/usr/sbin/asr","/usr/libexec/storagekitd","/usr/libexec/diskmanagementd","/System/Library/CoreServices/backupd.bundle/Contents/Resources/backupd",
                 "/usr/libexec/apfsd","/System/Library/Filesystems/apfs.fs/Contents/Resources/apfs.util",
                 "/System/Library/Filesystems/apfs.fs/Contents/Resources/fsck_apfs",
                 "/System/Library/Extensions/apfs.kext/Contents/MacOS/apfs"):
    if not Path(filename).is_file():
        print("ABSENT",filename)
        continue
    print("TOOL",filename)
    code=sp.run(["otool","-tvV",filename],capture_output=True,text=True,errors="replace")
    print("DISASSEMBLY",code.returncode)
    sites=[s.strip() for s in code.stdout.splitlines()
           if re.search(r"\bbl\s.*stub for: .*APFS.*(Stream|Change|SnapshotDiff|Extent|Delta|Track|Omap|Iterat|Clone|Purge)",s,re.I)]
    for s in sites[:80]:
        print("TOOL_CALL",s[:200])
    for s in sp.run(["strings","-a",filename],capture_output=True,text=True,errors="replace").stdout.splitlines():
        if re.search(r"^(?:_.*)?(?:delta_tree|extent_delta|snapshot_diff|apfs.*omap_track)|com\.apple\.apfs\.stream\.create\.",s,re.I):
            print("TOOL_STRING",s[:150])

sdk=Path(sp.check_output(["xcrun","--show-sdk-path"],text=True).strip())
for header in (sdk/"usr/include").rglob("*.h"):
    if not ("apfs" in str(header).lower() or header.name in ("attr.h","fsctl.h","fs_snapshot.h","fcntl.h")):
        continue
    for line in header.read_text(errors="replace").splitlines():
        if re.search("snapshot.*(diff|delta|change)|extent.*(change|delta)|apfs.*(stream|delta|diff|clone|track)|generation.*count|log2phys",line,re.I):
            print("HEADER",str(header.relative_to(sdk)),line[:180])
