"""Darwin I/O in three domains. Global driver telemetry includes unrelated activity."""
import ctypes as c
import json
import os
import plistlib
import resource
import subprocess
import time

libproc = c.CDLL("/usr/lib/libproc.dylib", use_errno=True)


def task_io():
    # Darwin rusage_info_v2 is a UUID followed by 18 uint64 values.
    data = c.create_string_buffer(160)
    if libproc.proc_pid_rusage(os.getpid(), 2, data):
        raise OSError(c.get_errno(), "proc_pid_rusage")
    return tuple(int.from_bytes(data.raw[i:i+8], "little") for i in (144, 152))


def drivers():
    # IOBlockStorageDriver.h kIOBlockStorageDriverStatisticsKey.
    try:
        rows = plistlib.loads(subprocess.check_output(
            ["/usr/sbin/ioreg","-a","-r","-c","IOBlockStorageDriver","-d","1"], timeout=15))
        return {str(row["IORegistryEntryID"]): (s["Bytes (Read)"], s["Bytes (Write)"])
                for row in rows if (s:=row.get("Statistics")) and
                "Bytes (Read)" in s and "Bytes (Write)" in s}
    except Exception as e:
        print("DRIVER_UNAVAILABLE", type(e).__name__)
        return {}


def delta(a, b):
    if not a or not b or any(x > y for x, y in zip(a,b)):
        return None
    return [y-x for x,y in zip(a,b)]


def measure(label, operation):
    wide = drivers()
    before = task_io()
    ru = resource.getrusage(0)
    t = time.monotonic_ns()
    result = operation()
    elapsed = time.monotonic_ns()-t
    end = resource.getrusage(0)
    after = task_io()
    final = drivers()
    wide_io = {k:delta(v,final.get(k)) for k,v in wide.items() if k in final}
    metrics = dict(label=label, wall_ns=elapsed, user_s=end.ru_utime-ru.ru_utime,
                   sys_s=end.ru_stime-ru.ru_stime, maxrss=end.ru_maxrss,
                   process_rw=delta(before, after), driver_rw=wide_io,
                   ru_oublock=end.ru_oublock-ru.ru_oublock)
    print("MEASURE",json.dumps(metrics,sort_keys=True),flush=True)
    return result
