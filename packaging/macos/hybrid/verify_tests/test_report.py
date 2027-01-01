"""Test the acceptance gate independently of the backup process."""

import copy
import io
import json
from pathlib import Path
import sys
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
import report


class ReceiptTest(unittest.TestCase):
    def setUp(self):
        tree = "a" * 64
        self.probes = dict(seed=[8600, 1, 140, 8596, 8321], forced=[8600, 1, 140, 8596, 8321], hybrid=[15, 2, 3, 20, 0], indexed=[9, 2, 2, 13, 0])
        self.log = [dict(event="CAPTURE", uuid="A")]
        for mode, probe in self.probes.items():
            if mode == "forced":
                self.log.extend([dict(event="CAPTURE", uuid="B"), dict(event="SAMPLED", seconds=0.25)])
            self.log.append(dict(event="MEASURE", mode=mode, rc=0, seconds=4, user=1, system=1, peak_rss=1, sampled_io=[1, 2]))
            self.log.append(dict(event="PUBLISHED", mode=mode, uuid="A" if mode == "seed" else "B", tree=tree, probes=probe, summary=dict(total_files_processed=8400, total_bytes_processed=10000)))
            if mode != "seed":
                self.log.append(dict(event="CHECKED", mode=mode, tree=tree, samples=8597))
        self.log.append(dict(event="COMPLETE", probes={k: v for k, v in self.probes.items() if k != "seed"}))

    def reduce(self, rows):
        lines = "".join("BENCH " + json.dumps(dict(profile="test", **r)) + "\n" for r in rows)
        return report.reduce_log(5, io.StringIO("BuildVersion: 25G342\n" + lines))

    def test_charge_both_samples(self):
        row, = self.reduce(self.log)
        self.assertEqual(4.25, row["hybrid_seconds"])
        self.assertEqual(4, row["indexed_seconds"])

    def test_reject_incomplete_or_mismatched_evidence(self):
        with self.assertRaises(AssertionError):
            self.reduce(self.log[:-1])
        for event, change in [("PUBLISHED", dict(tree="c" * 64)), ("PUBLISHED", dict(uuid="C")), ("CHECKED", dict(samples=0)), ("MEASURE", dict(rc=1))]:
            rows = copy.deepcopy(self.log)
            next(r for r in rows if r["event"] == event and r["mode"] == "hybrid").update(change)
            with self.subTest(event=event, change=change), self.assertRaises(AssertionError):
                self.reduce(rows)

    def test_reject_cold_access_or_full_walk(self):
        for mode, col, n in [("seed", 4, 0), ("hybrid", 4, 1), ("indexed", 4, 1), ("hybrid", 2, 140), ("hybrid", 3, 8596), ("hybrid", 0, 8600)]:
            rows = copy.deepcopy(self.log)
            next(r for r in rows if r["event"] == "PUBLISHED" and r["mode"] == mode)["probes"][col] = n
            with self.subTest(mode=mode, col=col), self.assertRaises(AssertionError):
                self.reduce(rows)
