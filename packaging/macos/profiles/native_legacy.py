"""Fixture generator and mutations from sclsj/restic f77c56e4, with a native-only measurement driver."""
import ctypes
import hashlib
import json
import os
from pathlib import Path
import random
import shutil
import time

MiB,GiB=1<<20,1<<30
libc=ctypes.CDLL(None,use_errno=True)

def free():
    return round(shutil.disk_usage(".").free/GiB,2)

def run(scenario,pair,snapshot,check,output):
    global case,src,n,size,guard,config,out
    case,guard,out=scenario,check,output
    src=Path("src")
    src.mkdir()
    n,max_gib,factor={"pilot":(20000,.25,4.5),"minimal":(9000000,10,2.3),"metadata":(4000000,19,2.3),"mixed":(3000000,16,2.3),"large":(500000,18,6.8),"append":(250000,30,2.55)}[case]
    initial_free=free()
    budget=min(max_gib,(initial_free-15-n*7000/GiB)/factor)
    size=int(budget*32)*4*MiB
    assert size>=4*MiB
    config=dict(case=case,small=n,dense_files=8,dense_bytes_each=size,initial_free_gib=initial_free)
    print("CONFIG",json.dumps(config),flush=True)
    os.umask(0o022)
    generate()
    a=snapshot()
    mutate()
    pair("legacy-"+case,a,snapshot(),case=="pilot")

def digest(k, prefix="new"):
    return hashlib.sha256(f"{prefix}-{k}".encode()).digest()


def folder(d):
    return src / f"g{d//100:04d}" / f"d{d%100:02d}"


def fill(f, amount, seed):
    rng = random.Random(seed)
    for _ in range(amount // MiB):
        f.write(rng.randbytes(MiB))


def generate():
    for d in range(n // 100):
        path = folder(d)
        path.mkdir(parents=True)
        for j in range(100):
            (path / f"f{j:02d}").write_bytes(digest(100*d+j, "old"))
        if d % 2000 == 1999:
            print("GENERATED", (d+1)*100, "free_GiB", free())
            guard()
    for j in range(8):
        with (src / f"b{j}").open("xb") as f:
            fill(f, size, j)
        guard()
    print("GENERATED", n, "tiny files + dense GiB", size*8/GiB, "free_GiB", free())


def mutate():
    count = 0
    start = time.monotonic()
    if case in ("large", "pilot", "append"):
        for j in range(8):
            path = src / f"b{j}"
            with path.open("r+b") as f:
                if case == "append" or j % 2:
                    f.seek(0, 2)
                    fill(f, size // 4, j+20)
                else:
                    # Overwrite every fourth MiB throughout each even file.
                    rng = random.Random(j+10)
                    for offset in range(0, size, 4*MiB):
                        f.seek(offset)
                        f.write(rng.randbytes(MiB))
            count += 1
    if case not in ("large", "append"):
        for d in range(n // 100):
            path = folder(d)
            edits = 25
            if case == "minimal":
                edits = int(d % 100 == 0)
            elif case in ("mixed", "pilot") and d % 100 < 20:
                edits = 100
            for j in range(edits):
                p = path / f"f{j:02d}"
                val = digest(d*100+j)
                if case == "metadata":
                    if j % 2 == 0:
                        os.chmod(p, 0o600)
                    elif libc.setxattr(os.fsencode(p), b"com.example.matrix", val, 32, 0, 0):
                        raise OSError(ctypes.get_errno(), "xattr")
                elif j % 5 == 0:
                    st = p.stat()
                    p.write_bytes(val)
                    os.utime(p, ns=(st.st_atime_ns, st.st_mtime_ns))
                elif j % 5 == 1:
                    with p.open("ab") as f:
                        f.write(val)
                elif j % 5 == 2:
                    p.rename(str(p)+"-moved")
                elif j % 5 == 3:
                    p.unlink()
                    Path(str(p)+"-added").write_bytes(val)
                else:
                    os.truncate(p, 7)
                count += 1
            if d % 2000 == 1999:
                print("MUTATING", count, "free_GiB", free())
                guard()
    config.update(changed=count, mutation_wall=round(time.monotonic()-start, 2))
    (out / "config.json").write_text(json.dumps(config, indent=2))
    print("CHANGED", count, "free_GiB", free())
