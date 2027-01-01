"""Portable contract tests. Never load the native sampler on a developer Mac."""

import errno
from pathlib import Path
import sys
import unittest
from unittest.mock import Mock, patch

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
import writers


class WriterTests(unittest.TestCase):
    def setUp(self):
        self.probe = Mock()
        self.probe.fixture_start.side_effect = lambda pid: pid * 1000

        def collect(pid, stamp, dev, ids, capacity):
            self.assertEqual(stamp, pid * 1000)
            self.assertEqual(dev, Path(".").stat().st_dev)
            ids[:3] = [pid, 2**60 + 12, pid]
            return 3

        self.probe.fixture_objects.side_effect = collect
        probe = patch.object(writers, "_probe", return_value=self.probe)
        stamps = patch.object(writers, "_starts", {})
        probe.start()
        stamps.start()
        self.addCleanup(probe.stop)
        self.addCleanup(stamps.stop)

    def test_union_preserves_full_inode_and_deduplicates(self):
        self.assertEqual(writers.sample([42, 43], "."), {42, 43, 2**60 + 12})

    def test_missing_or_invalid_identity(self):
        for pids in ([], [1], [-1], [2**32 + 1], [2.5]):
            with self.subTest(pids=pids), self.assertRaises(ValueError):
                writers.sample(pids, ".")
        self.probe.fixture_start.side_effect = [0]
        with self.assertRaises(RuntimeError):
            writers.sample([42], ".")

    def test_replaced_process_between_samples(self):
        writers.sample([42], ".")
        self.probe.fixture_start.side_effect = [9000]
        with self.assertRaises(RuntimeError):
            writers.sample([42], ".")
        self.assertEqual(self.probe.fixture_objects.call_count, 1)

    def test_earlier_process_exited_during_collection(self):
        self.probe.fixture_start.side_effect = [42000, 43000, 0]
        with self.assertRaises(RuntimeError):
            writers.sample([42, 43], ".")

    def test_no_partial_results(self):
        for result in (-errno.ESRCH, -errno.EIO, -errno.ENOSPC, -errno.EOVERFLOW, 65537):
            self.probe.fixture_objects.side_effect = [0, result]
            with self.subTest(result=result), self.assertRaises(RuntimeError):
                writers.sample([42, 43], ".")


if __name__ == "__main__":
    unittest.main()
