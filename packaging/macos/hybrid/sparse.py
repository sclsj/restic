"""Two TiB of logical data from the historical TestNativeSparseStep workload."""

import fcntl
import os
import struct

from workers import guard


class Sparse:
    size = 32 << 30

    def __init__(self, src):
        guard()
        self.src = src
        self.names = [f"vm{i:02d}/disk" for i in range(64)]

    def seed(self):
        self.src.mkdir()
        for i, name in enumerate(self.names):
            p = self.src / name
            p.parent.mkdir()
            with p.open("xb", buffering=0) as f:
                f.truncate(self.size)
                if i:
                    for off, value in [(0, bytes([i])), ((4 << 30) - 1, bytes([i, 12, 34])), (16 << 30, bytes([i]) * (128 << 10)), (self.size - 1, b"O")]:
                        assert os.pwrite(f.fileno(), value, off) == len(value)

    def change(self):
        for i in range(1, 64, 8):
            with (self.src / self.names[i]).open("r+b", buffering=0) as f:
                if i % 16 == 1:
                    fcntl.fcntl(f, 99, struct.pack("=IIqq", 0, 0, 16 << 30, 128 << 10))
                else:
                    f.truncate(8 << 30)
                    f.truncate(self.size)
                assert os.pwrite(f.fileno(), b"\xad\xfe", (24 << 30) + 4095) == 2

    def validate(self, old, new):
        for i, name in enumerate(self.names):
            with (old / name).open("rb") as a, (new / name).open("rb") as b:
                assert os.fstat(a.fileno()).st_size == os.fstat(b.fileno()).st_size == self.size
                assert os.pread(a.fileno(), 1, 16 << 30) == bytes([i])
                assert os.pread(b.fileno(), 1, 16 << 30) == bytes([0 if i % 8 == 1 else i])
                assert os.pread(b.fileno(), 2, (24 << 30) + 4095) == (b"\xad\xfe" if i % 8 == 1 else bytes(2))
                assert os.pread(b.fileno(), 1, self.size - 1) == (bytes(1) if not i or i % 16 == 9 else b"O")
        print("SPARSE_WITNESSES disks=64 punched=4 regrown=4 all_hole=1", flush=True)

    def gap_start(self):
        pass

    def gap_end(self):
        pass

    def close(self):
        pass
