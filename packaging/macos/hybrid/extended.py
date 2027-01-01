"""Four frozen endpoints for the 81 historical mutation cases and logical reads of transparently compressed files."""
import ctypes
import hashlib
import os
from pathlib import Path
import subprocess
import sys


# Read only the independently pinned 3d9a6a0b732c6ff1992f70bbb163bb029cbc98d4 mutation fixture and its native I/O helper source.
_COVERAGE = "81180257dcda68b0c9b55e849a9a252b1700283f7b8ef5605411f98506769332"
_IO = "9ab5b7806dbf552ab864671af113d371517dd9fd2cd1443623597a58bf8b68ee"
_COMPRESSED = 0x20  # Darwin UF_COMPRESSED
# Both historical jobs saw these specific changes with equal stat fields. Verify the effects independently, and report whether they were silent on this run.
_WITNESSES = {
    "AB": {
        "data": {"fork-data-pair", "mmap-dual"},
        "xattr": {"fork-data-pair", "fork-detached", "fork-regrow", "fork-shrink"},
    },
    "BC": {
        "data": {"atomic-dirs", "fd-after-move", "fd-unlink", "hardlink-metadata", "link-to-replaced",
                 "old-alias", "reparent", "symlink-old-target", "tree-clone"},
        "xattr": {"fork-detached", "fork-regrow"},
    },
    "CD": {},
}


def _checked(path, digest):
    raw = path.read_bytes()
    if hashlib.sha256(raw).hexdigest() != digest:
        raise ValueError(f"wrong revision of {path.name}")
    return raw.decode()


def _phases(path):
    """Keep the original syscall sequences and observation routine, leaving all snapshot ownership and verification with the driver."""
    s = _checked(path, _COVERAGE)
    for old, new in [
        ('root=Path("src")', 'root=fixture_root'),
        ('os.link(p,"external")', 'os.link(p,external)'),
        ('Path("external").write_bytes', 'external.write_bytes'),
        ('return pins[s["SnapshotUUID"]][1]/str(path.absolute()).lstrip("/")', 'return s/path.relative_to(root)'),
        ('if phase in ("AB","BC"):assert counts["changed"]>=40,counts',
         'if phase in ("AB","BC"):assert counts["changed"]>=40,counts\n    return dict(counts)'),
    ]:
        if s.count(old) != 1:
            raise ValueError(f"missing unique fixture anchor {old}")
        s = s.replace(old, new)
    blocks = []
    for marker in ('a=snapshot()', 'b=snapshot()\nobserve(a,b,"AB")', 'c=snapshot()\nobserve(b,c,"BC")', 'd=snapshot()'):
        if s.count(marker) != 1:
            raise ValueError(f"missing unique snapshot anchor {marker}")
        before, s = s.split(marker)
        blocks.append(compile(before, f"{path}:phase-{len(blocks)}", "exec"))
    return blocks


def make(src):
    src = Path(src)
    if not (__debug__ and sys.platform == "darwin" and os.geteuid() == 0
            and os.getenv("GITHUB_ACTIONS") == "true" and os.getenv("RESTIC_EPHEMERAL_MAC") == "1"
            and os.getenv("RUNNER_ENVIRONMENT") == "github-hosted"):
        raise RuntimeError("requires a disposable GitHub-hosted Mac")
    if (not src.is_absolute() or src.name != "src" or src.parent.resolve(strict=True) != src.parent
            or src.parent.parent != Path("/private/tmp") or os.path.lexists(src)):
        raise ValueError(f"expected an absent synthetic src inside a new /private/tmp job directory, got {src}")
    lab = Path(__file__).resolve().parents[3] / "overnight/packaging/macos/replication"
    runner = Path(os.environ["RUNNER_TEMP"]).resolve(strict=True)
    _checked(lab / "io.c", _IO)
    if not (runner / "darwin-io").is_file() or (runner / "darwin-io").is_symlink():
        raise FileNotFoundError("expected the compiled overnight darwin-io helper")
    return _Extended(src, runner, _phases(lab / "coverage.py"))


def _payload(kind, generation):
    # The two larger patterns yielded storage-backed resource forks in the original producer/compression.py experiment.
    if kind == 0:
        return bytes([65 + generation]) * 2048
    if kind == 1:
        return bytes(range(251)) * 3500 + bytes([generation])
    block = b"".join(hashlib.sha256(str(i).encode()).digest() for i in range(512))
    return block * 48 + bytes([generation])


class _Extended:
    def __init__(self, src, runner, phases):
        self.src = src
        self.outside = src.parent / "extended-outside"
        self.phases = phases
        self.current = -1
        self.scope = dict(ctypes=ctypes, hashlib=hashlib, libc=ctypes.CDLL(None, use_errno=True),
                          os=os, Path=Path, subprocess=subprocess, fixture_root=src,
                          external=self.outside / "external", runner=runner)

    def seed(self):
        if self.current != -1:
            raise RuntimeError("fixture already seeded")
        self.outside.mkdir(mode=0o700)
        exec(self.phases[0], self.scope)
        assert len(self.scope["cases"]) == 81
        self._seed_compressed()
        self.current = 0

    def _seed_compressed(self):
        folder = self.src / "compression"
        folder.mkdir()
        for kind in range(3):
            plain = self.outside / f"plain-{kind}"
            payload = _payload(kind, 0)
            plain.write_bytes(payload)
            for name in ("expand", "change", "replace"):
                dest = folder / f"{name}-{kind}"
                subprocess.run(["/usr/bin/ditto", "--hfsCompression", plain, dest], check=True)
                assert dest.read_bytes() == payload
            os.link(folder / f"change-{kind}", folder / f"alias-{kind}")
            self.scope["check"](self.scope["libc"].clonefile(
                os.fsencode(folder / f"expand-{kind}"), os.fsencode(folder / f"clone-{kind}"), 0))

    def _change_compressed(self, step):
        # UF_COMPRESSED is a storage flag that restic explicitly refuses to synthesize. Expand all selected A files by B so each incremental can undergo strict metadata restore verification.
        folder = self.src / "compression"
        for kind in range(3):
            if step == 1:
                with (folder / f"alias-{kind}").open("r+b", buffering=0) as f:
                    assert os.pwrite(f.fileno(), b"mutation", 500) == 8
                dest = folder / f"replace-{kind}"
                dest.unlink()
                dest.write_bytes(_payload(kind, 1))
                for name in ("expand", "clone"):
                    p = folder / f"{name}-{kind}"
                    if p.stat().st_flags & _COMPRESSED:
                        if Path("/usr/bin/afscexpand").is_file():
                            subprocess.run(["/usr/bin/afscexpand", p], check=True)
                        else:
                            with p.open("r+b", buffering=0) as f:
                                assert os.pwrite(f.fileno(), _payload(kind, 0)[:1], 0) == 1
            elif step == 2:
                with (folder / f"clone-{kind}").open("r+b", buffering=0) as f:
                    assert os.pwrite(f.fileno(), b"after", 150) == 5

    def change(self, step):
        if step not in (1, 2, 3) or self.current != step - 1:
            raise ValueError(f"out-of-order mutation {step} after {self.current}")
        exec(self.phases[step], self.scope)
        self._change_compressed(step)
        self.current = step

    @staticmethod
    def _check_compressed(root, generation):
        folder = root / "compression"
        compressed = []
        for kind in range(3):
            for name in ("expand", "clone", "change", "alias", "replace"):
                path = folder / f"{name}-{kind}"
                expected = bytearray(_payload(kind, int(name == "replace" and generation >= 1)))
                if name in ("change", "alias") and generation >= 1:
                    expected[500:508] = b"mutation"
                if name == "clone" and generation >= 2:
                    expected[150:155] = b"after"
                assert path.read_bytes() == expected, (generation, path)
                if path.stat().st_flags & _COMPRESSED:
                    compressed.append(path.name)
            assert (folder / f"change-{kind}").samefile(folder / f"alias-{kind}")
        if generation == 0:
            assert all(f"expand-{k}" in compressed for k in (1, 2)), ("missing compressed seed", compressed)
        else:
            assert not compressed, ("unexpected persistent storage flag", compressed)
        return len(compressed)

    def _check_witnesses(self, old, new, label):
        view = self.scope["snapshot_state"]
        required = _WITNESSES[label]
        names = set().union(*required.values())
        silent = []
        for name in sorted(names):
            left, right = view(old, name), view(new, name)
            shared = left.keys() & right.keys()
            for i, field in enumerate(("data", "xattr")):
                if name in required[field]:
                    assert any(left[p][i] != right[p][i] for p in shared), (label, name, field)
            if any(left[p][:2] != right[p][:2] and left[p][2] == right[p][2] for p in shared):
                silent.append(name)
        print("HISTORICAL_EFFECTS", label, "verified", len(names), "still_silent", len(silent),
              "now_visible", sorted(names.difference(silent)), flush=True)

    def validate(self, step, old, new):
        """Compare the real frozen sources independently after the caller has run its selectors."""
        if step not in (1, 2, 3) or step > self.current:
            raise ValueError(f"uncaptured step {step}")
        old, new = Path(old), Path(new)
        for path in (old, new):
            if not path.is_absolute() or path.name != "src" or not os.statvfs(path).f_flag & os.ST_RDONLY:
                raise ValueError(f"expected a frozen src directory, got {path}")
        assert old != new and not old.samefile(new)
        label = "ABCD"[step - 1:step + 1]
        counts = self.scope["observe"](old, new, label)
        assert sum(counts.get(k, 0) for k in ("changed", "same", "unsupported")) == 81
        assert self.scope["skips"] <= {"fork-punch"}, self.scope["skips"]
        self._check_witnesses(old, new, label)
        before = self._check_compressed(old, step - 1)
        after = self._check_compressed(new, step)
        print("EXTENDED_WITNESSES", label, "historical=81", "logical_paths=15",
              "compressed_before", before, "compressed_after", after, "unsupported", sorted(self.scope["skips"]), flush=True)
        return counts

    def close(self):
        hold = self.scope.get("hold", [])
        for region in hold:
            region.close()
        hold.clear()
