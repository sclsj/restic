"""Isolate APFS allocation per write pattern on an empty Actions volume."""
import ctypes
import os
from pathlib import Path
import shutil
import sys
import tempfile
import time

if sys.platform != "darwin" or os.getenv("GITHUB_ACTIONS") != "true" or not __debug__:
    raise SystemExit("hosted macOS Actions only")

clonefile = ctypes.CDLL(None, use_errno=True).clonefile
block = b"x"*4096
with tempfile.TemporaryDirectory(dir="/private/tmp") as temp:
    root = Path(temp)
    for size in (1093, 14362, 225280, 2841003, 76125272):
        for mode in ("dense", "clone", "head", "tail", "hole", "extend"):
            if mode=="dense" and size > 256*1024:
                continue
            if size<=4096 and mode in ("head","tail","extend"):
                continue
            target = root/f"{size}-{mode}"
            target.mkdir()
            n = 2048 if size<=16384 else 512 if size<1<<20 else 64
            source = target/"template"
            source.write_bytes(b"a"*size)
            os.sync()
            start = shutil.disk_usage(root).free
            blocks = 0
            for i in range(n):
                p = target/str(i)
                if mode=="clone":
                    if clonefile(os.fsencode(source),os.fsencode(p),0):
                        raise OSError(ctypes.get_errno(), "clonefile")
                else:
                    with open(p,"xb",buffering=0) as f:
                        if mode=="dense":
                            f.write(b"b"*size)
                        elif mode=="extend":
                            f.write(block)
                            f.truncate(size)
                        else:
                            f.truncate(size)
                            if mode!="hole":
                                f.write(block)
                                if mode=="tail":
                                    f.seek(size-4096)
                                    f.write(block)
                assert p.stat().st_size==size
                blocks += p.stat().st_blocks*512
            os.sync()
            time.sleep(.25)
            end = shutil.disk_usage(root).free
            settled = sum((target/str(i)).stat().st_blocks*512 for i in range(n))
            print("COST", size, mode, "immediate", blocks//n, "settled", settled//n,
                  "volume-per-inode", (start-end)//n, flush=True)
            shutil.rmtree(target)
