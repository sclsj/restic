"""Run with python3 -B -m unittest discover -s packaging/macos/hybrid/verify_tests."""

import os
from pathlib import Path
import runpy
import sys
import tempfile
import unittest

if sys.platform == "darwin":
    verifier = runpy.run_path(str(Path(__file__).resolve().parents[1] / "verify.py"))


@unittest.skipUnless(sys.platform == "darwin", "Darwin filesystem metadata")
class RestoreChecks(unittest.TestCase):
    def setUp(self):
        work = tempfile.TemporaryDirectory()
        self.addCleanup(work.cleanup)
        self.source, self.copy = (Path(work.name) / name for name in ("source", "copy"))
        for root in (self.source, self.copy):
            root.mkdir()
            (root / "file").write_bytes(b"old")
            (root / "alias").hardlink_to(root / "file")
            (root / "link").symlink_to("missing")
            os.mkfifo(root / "fifo")
            with (root / "sparse").open("wb") as stream:
                stream.seek(8 << 30)
                stream.write(b"!")
            self.reset_times(root)
        self.assertEqual(verifier["verify"](self.source, self.copy), 6)

    def reset_times(self, root):
        for path in [*root.iterdir(), root]:
            verifier["_darwin"]["seed_times"](path)

    def test_different_content_inside_hole(self):
        with (self.copy / "sparse").open("r+b") as stream:
            stream.seek(4 << 30)
            stream.write(b"?")
        self.reset_times(self.copy)
        with self.assertRaisesRegex(AssertionError, "file contents"):
            verifier["verify"](self.source, self.copy)

    def test_alias_split_and_accidental_merge(self):
        alias = self.copy / "alias"
        alias.unlink()
        alias.write_bytes(b"old")
        self.reset_times(self.copy)
        for a, b in ((self.copy, self.source), (self.source, self.copy)):
            with self.assertRaisesRegex(AssertionError, "hard-link topology"):
                verifier["verify"](a, b)

    def test_empty_attribute_distinct_from_absent(self):
        self.assertEqual(verifier["_lib"].setxattr(
            os.fsencode(self.copy / "file"), b"com.example.empty", b"", 0, 0, 1), 0)
        self.reset_times(self.copy)
        with self.assertRaisesRegex(AssertionError, "xattrs"):
            verifier["verify"](self.source, self.copy)

    def test_exact_names_and_targets(self):
        link = self.copy / "link"
        link.unlink()
        link.symlink_to("another")
        self.reset_times(self.copy)
        with self.assertRaisesRegex(AssertionError, "symlink target"):
            verifier["verify"](self.source, self.copy)
        (self.copy / "extra").touch()
        self.reset_times(self.copy)
        with self.assertRaisesRegex(AssertionError, "extra"):
            verifier["verify"](self.source, self.copy)

    def test_witnesses(self):
        names, silent = verifier["_witnesses"]()
        self.assertEqual((len(names), len(silent)), (71, 26))
        self.assertLess(silent, names)
        self.assertIn("sqlite/db-shm", silent)
        self.assertIn("control-gap/data", silent)
        self.assertEqual(sum(name.startswith("map-") for name in silent), 24)
