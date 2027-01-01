"""Independent writers with simultaneous gap, read-only, hot and protected mappings."""

from pathlib import Path
import ctypes as c
import mmap
import os
import subprocess
import sys


def guard():
    assert __debug__ and os.geteuid() == 0 and os.getenv("RUNNER_ENVIRONMENT") == "github-hosted" and os.getenv("RESTIC_EPHEMERAL_MAC") == "1"
    assert Path.cwd().parent == Path("/private/tmp") and Path.cwd().name.startswith("measured-")


def child(number):
    root = Path("src") / f"writer-{number:02d}"
    for name in ["open", "mapped", "alias", "closed", "gap", "quiet", "protected", "reader"]:
        d = root / name
        d.mkdir(parents=True)
        if name == "alias":
            os.link(root / "mapped" / "data", d / "data")
        else:
            (d / "data").write_bytes(b"A" * 4096)

    def mapping(name):
        with open(root / name / "data", "r+b", buffering=0) as f:
            return mmap.mmap(f.fileno(), 0, access=mmap.ACCESS_WRITE, trackfd=False)

    with open(root / "reader" / "data", "rb") as f:
        reader = mmap.mmap(f.fileno(), 0, access=mmap.ACCESS_READ, trackfd=False)
    with open(root / "quiet" / "data", "rb") as f:
        quiet = mmap.mmap(f.fileno(), 0, access=mmap.ACCESS_READ, trackfd=False)
    protected = mapping("protected")
    detached = mapping("reader")
    for region in (protected, detached):
        region[:] = b"H" * 4096
        region.flush()
    m = mapping("mapped")
    m[:] = b"H" * 4096
    m.flush()
    with open(root / "open" / "data", "r+b", buffering=0) as writer:
        print("ready", flush=True)
        assert input() == "change"
        writer.write(b"B" * 4096)
        os.fsync(writer.fileno())
        protected[:] = b"P" * 4096
        address = c.addressof(c.c_char.from_buffer(protected))
        assert c.CDLL(None).mprotect(c.c_void_p(address), c.c_size_t(4096), mmap.PROT_READ) == 0
        detached[:] = b"R" * 4096
        detached.close()
        assert reader[0] == ord("R")
        m[:] = b"M" * 4096
        (root / "closed" / "data").write_bytes(b"C" * 4096)
        print("changed", flush=True)
        assert input() == "gap"
        short = mapping("gap")
        short[:] = b"G" * 4096
        print("gap", flush=True)
        assert input() == "release-gap"
        short.close()
        print("released", flush=True)
        assert input() == "done"
    m.close()
    protected.close()
    reader.close()
    quiet.close()


class Workers:
    def __init__(self, src):
        guard()
        self.src = src
        self.children = []
        self.regions = []

    @property
    def pids(self):
        return [p.pid for p in self.children]

    def exchange(self, cmd, expected):
        for p in self.children:
            if cmd:
                print(cmd, file=p.stdin, flush=True)
        for p in self.children:
            assert p.stdout.readline().strip() == expected, (p.pid, cmd)

    def seed(self):
        self.src.mkdir()
        # Single-link files under quiet ancestors. This reproduces the observed metadata shape, without assuming what wrote the personal files.
        for i in range(120):
            folder = self.src / "stationary" / str(i) / "leaf"
            folder.mkdir(parents=True)
            path = folder / "data"
            path.write_bytes(b"A" * 32768)
            with path.open("r+b") as f:
                region = mmap.mmap(f.fileno(), 0, access=mmap.ACCESS_WRITE, trackfd=False)
            region[0] = 1
            region.flush()
            self.regions.append(region)
        for i in range(32):
            self.children.append(subprocess.Popen([sys.executable, "-IB", str(Path(__file__).resolve()), str(i)], stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True))
        self.exchange(None, "ready")

    def change(self):
        self.exchange("change", "changed")
        for region in self.regions:
            region[5000] = 2

    def gap_start(self):
        self.exchange("gap", "gap")

    def gap_end(self):
        self.exchange("release-gap", "released")

    def close(self):
        for m in self.regions:
            m.close()
        for p in self.children:
            print("done", file=p.stdin, flush=True)
        for p in self.children:
            assert p.wait(timeout=20) == 0

    def validate(self, a, b):
        silent = 0
        for i in range(120):
            name = Path("stationary") / str(i) / "leaf/data"
            x, y = a / name, b / name
            assert x.read_bytes()[5000] == 65 and y.read_bytes()[5000] == 2
            sa, sb = x.stat(), y.stat()
            assert sa.st_nlink == sb.st_nlink == 1
            silent += all(getattr(sa, k) == getattr(sb, k) for k in ("st_ino", "st_size", "st_mtime_ns", "st_ctime_ns"))
        assert silent == 120, silent
        for i in range(32):
            for name, value in dict(open=b"B", mapped=b"M", alias=b"M", closed=b"C", gap=b"G", protected=b"P", reader=b"R", quiet=b"A").items():
                rel = Path(f"writer-{i:02d}") / name / "data"
                assert (b / rel).read_bytes() == value * 4096, rel
                assert ((a / rel).read_bytes() != (b / rel).read_bytes()) == (name != "quiet"), rel
        print("WORKER_WITNESSES processes=32 active=224 quiet=32 stationary_silent=120", flush=True)


if __name__ == "__main__":
    guard()
    child(int(sys.argv[1]))
