"""Sample only the fixture process and its declared children on a disposable Mac.

Call cursor(src) before the seed, and sample(pids, src) on both sides of each snapshot. Take the union of the observations. A process or mapping can appear and disappear between samples. An empty result never certifies clean bytes.
"""

import ctypes as c
import functools
import os
from pathlib import Path
import secrets
import tempfile
import time


@functools.cache
def _probe():
    if os.environ.get("GITHUB_ACTIONS") != "true" or os.environ.get("RUNNER_ENVIRONMENT") != "github-hosted":
        raise RuntimeError("writer probe requires a disposable hosted fixture")
    probe = c.CDLL(str(Path(os.environ["RUNNER_TEMP"]) / "writers.dylib"))
    probe.fixture_start.argtypes = [c.c_int]
    probe.fixture_start.restype = c.c_uint64
    probe.fixture_objects.argtypes = [c.c_int, c.c_uint64, c.c_uint32, c.POINTER(c.c_uint64), c.c_int]
    probe.fixture_objects.restype = c.c_int
    probe.fixture_anchor.argtypes = [c.c_int32, c.c_char_p]
    probe.fixture_anchor.restype = c.c_uint64
    probe.event_uuid.argtypes = [c.c_int32, c.c_char_p]
    probe.event_uuid.restype = c.c_int
    probe.device_boundary.argtypes = [c.c_int32]
    probe.device_boundary.restype = c.c_uint64
    return probe


_starts = {}


def sample(pids, root):
    """Return regular-file IDs for writable FDs and every visible file mapping."""
    pids = tuple(pids)
    if not pids or any(type(pid) is not int or not 1 < pid < 2**31 for pid in pids):
        raise ValueError("require an explicit, nonempty fixture PID list")
    probe = _probe()
    dev = os.stat(root).st_dev
    if not dev:
        raise RuntimeError("invalid source device")
    stamps = {}
    for pid in pids:
        start = probe.fixture_start(pid)
        if not start or _starts.setdefault(pid, start) != start:
            raise RuntimeError(f"lost or replaced fixture process {pid}")
        stamps[pid] = start
    ids = (c.c_uint64 * 65536)()
    result = set()
    for pid, start in stamps.items():
        count = probe.fixture_objects(pid, start, dev, ids, len(ids))
        if count < 0 or count > len(ids):
            raise RuntimeError(f"incomplete writer sample for PID {pid}: {count}")
        result.update(ids[:count])
    for pid, start in stamps.items():
        if probe.fixture_start(pid) != start:
            raise RuntimeError(f"fixture process changed during sample: {pid}")
    if os.stat(root).st_dev != dev:
        raise RuntimeError("source device changed during sample")
    return result


def _uuid(probe, dev):
    value = c.create_string_buffer(37)
    if not probe.event_uuid(dev, value) or len(value.value) != 36:
        raise RuntimeError("missing FSEvents device UUID")
    return value.value.decode("ascii")


def cursor(root):
    """Return a pre-snapshot device journal boundary and FSEvents store UUID."""
    probe = _probe()
    src = Path(root).resolve(strict=True)
    dev = src.stat().st_dev
    if not src.is_dir() or not dev or src.parent == src or src.parent.stat().st_dev != dev:
        raise ValueError("require a synthetic directory with a same-device sibling")
    uuid = _uuid(probe, dev)
    # Separate setup from later edits. This is outside the archive and never part of the measurement. Keep padding in the disposable VM so deleting it does not flood the replay window. Do not pad using source files.
    noise = Path(tempfile.mkdtemp(prefix="hybrid-events-", dir=src.parent))
    marker = probe.fixture_anchor(dev, os.fsencode(noise / secrets.token_hex(16)))
    if not 1 < marker < 2**64 - 1:
        raise RuntimeError("missing or unsafe device marker")
    for batch in range(6):
        group = noise / str(batch)
        group.mkdir()
        for i in range(9000):
            (group / f"{i:05d}-synthetic-unrelated-events").touch(exist_ok=False)
        time.sleep(2)
        boundary = probe.device_boundary(dev)
        if batch >= 1 and marker < boundary < 2**64 - 1:
            if src.stat().st_dev != dev or _uuid(probe, dev) != uuid:
                raise RuntimeError("device or history changed while establishing cursor")
            print(f"HYBRID_CURSOR marker={marker} boundary={boundary} batches={batch+1}", flush=True)
            return boundary, uuid
    raise RuntimeError("device history did not advance past fixture setup")


def next_cursor(root, previous, uuid):
    """After the seed, overlap old history if the journal has not advanced yet. No extra source writes are required."""
    probe = _probe()
    dev = root.stat().st_dev
    boundary = probe.device_boundary(dev)
    if not previous <= boundary < 2**64 - 1 or _uuid(probe, dev) != uuid:
        raise RuntimeError("inconsistent device history during the chain")
    return boundary
