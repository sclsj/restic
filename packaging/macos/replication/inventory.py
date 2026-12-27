"""Enumerate candidate mutation interfaces and direct ARM64 stub sites without executing the target programs."""
import collections
import os
from pathlib import Path
import platform
import re
import subprocess as sp

assert os.getenv("RUNNER_ENVIRONMENT")=="github-hosted" and platform.system()=="Darwin" and platform.machine()=="arm64" and os.geteuid()!=0
def run(*args):
    return sp.run(args,stdout=sp.PIPE,stderr=sp.PIPE,text=True,errors="replace")

print("BUILD",run("/usr/bin/sw_vers","-buildVersion").stdout.strip())
sdk=Path(sp.check_output(["xcrun","--show-sdk-path"],text=True).strip())/"usr/include"
print("SDK_VERSION",run("xcrun","--show-sdk-version").stdout.strip())
pat=re.compile(r"^(?:_+)?(?:open(?:at)?(?:_dprotected_np|_extended)?|creat|truncate|ftruncate|p?writev?|aio_write|aio_fsync|lio_listio|guarded_(?:open|write|pwrite|writev)_np|mmap|msync|munmap|mprotect|fsync|fdatasync|fcntl|ioctl|fsctl|ffsctl|setattrlist(?:at)?|fsetattrlist|[fl]?(?:set|remove)xattr|[fl]?(?:chmod|chown|chflags|utimes)(?:at|_extended)?|utimensat|futimens|acl_(?:set|delete)_\w+|copyfile|fcopyfile|clonefile(?:at)?|fclonefileat|copyfileat|exchangedata|rename(?:at)?(?:x_np)?|(?:symlink|link|unlink|mkdir|mkfifo|mknod)(?:at|_extended)?|removefile|remove|rmdir|undelete|setxattrat|mkstemp|mkdtemp|fopen|fwrite|APFSStream\w+|fs_snapshot_\w+)(?:_nocancel)?(?:\$\w+)*$")
for h in ("sys/syscall.h","sys/fcntl.h","sys/attr.h","sys/xattr.h","sys/clonefile.h","sys/stdio.h","sys/stat.h","sys/fsctl.h","copyfile.h","stdio.h"):
    p=sdk/h
    if not p.is_file():
        print("NO_HEADER",h)
        continue
    for num,line in enumerate(p.read_text(errors="replace").splitlines(),1):
        m=re.match(r"\s*#\s*define\s+(\w+)\s+(\S+)",line)
        if not m:continue
        k,v=m.groups()
        if (k.startswith("SYS_") and pat.fullmatch(k[4:])) or re.match(r"^(?:F_(?:PUNCH|TRIM|TRANSFER|MOVEDATAEXTENTS|MAKECOMPRESSED|PREALLOCATE|ALLOCATE|SET|ZERO|COLLAPSE|INSERT|FULLFSYNC|BARRIER)|COPYFILE_|XATTR_|RENAME_|CLONE_|UF_|SF_|ATTR_CMN(?:EXT)?_.*SETMASK)",k):
            print("SDK",h,num,k,v)

total=0
for name in "/bin/cp /bin/mv /bin/ln /bin/rm /bin/chmod /bin/chflags /usr/sbin/chown /usr/bin/touch /usr/bin/ditto /usr/bin/xattr /usr/bin/rsync /usr/bin/tar /usr/bin/zip /usr/bin/afscexpand /usr/bin/compression_tool /usr/bin/tmutil /usr/sbin/asr /System/Library/CoreServices/TimeMachine/backupd /usr/libexec/apfsd /System/Library/Filesystems/apfs.fs/Contents/Resources/apfs.util /System/Library/Extensions/apfs.kext/Contents/MacOS/apfs".split():
    if not Path(name).is_file():
        print("ABSENT",name)
        continue
    archs=run("lipo","-archs",name).stdout.split()
    arch=next((a for a in ("arm64e","arm64") if a in archs),None)
    if not arch:
        print("NO_ARM_SLICE",name)
        continue
    print("IMAGE",name,arch,run("dwarfdump","--uuid",name).stdout.strip().replace("\n"," "))
    nm=run("nm","-arch",arch,"-uj",name)
    asm=run("otool","-arch",arch,"-tvV",name)
    imported={x.strip() for x in nm.stdout.splitlines() if pat.fullmatch(x.strip())}
    sites=collections.defaultdict(list)
    for line in asm.stdout.splitlines():
        m=re.match(r"\s*([\da-fA-F]+)\s+(bl|b)\s+.*?symbol stub for:\s*(\S+)",line)
        if m and pat.fullmatch(m[3]):sites[m[3],m[2]].append(m[1])
    n=sum(map(len,sites.values()))
    print("SCAN",name,"nm_rc",nm.returncode,"otool_rc",asm.returncode,"imports",len(imported),"direct_sites",n)
    if not asm.returncode: total+=n
    for (symbol,op),addr in sorted(sites.items()):
        print("CALL" if op=="bl" else "TAIL_BRANCH",name,symbol,len(addr),",".join(addr))
    if not nm.returncode and not asm.returncode:
        for symbol in sorted(imported-{k[0] for k in sites}):print("IMPORT_ONLY",name,symbol)
assert total>0
print("SCAN_OK",total)
