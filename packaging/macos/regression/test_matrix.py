import unittest

from matrix import check


def sample():
    log = ["NATIVE phase=smoke accepted=true ms=5"]
    for mode in ("forced", "walk", "native"):
        log += [
            f"WORKLOAD mode={mode} phase=smoke ms=1 cpu_ms=2 allocated=4 opens=3 reads=2 logical=3 new_data=1 puts=1 sent=4 gets=0 received=0 disk=5",
            f"RESULT phase=smoke mode={mode} equal=true fallback=false tree_equal=true differences=0 tree=abc rechunked=0",
        ]
    return "\n".join(log + ["FINISHED phase=smoke modes=3 failed=false"])


class EvidenceTest(unittest.TestCase):
    def test_success(self):
        self.assertEqual(len(check("smoke", sample())), 3)

    def test_false_success(self):
        for old, new in (("fallback=false", "fallback=true"), ("mode=native", "mode=walk"),
                         ("accepted=true", "accepted=false"), ("differences=0", "differences=1"),
                         ("tree_equal=true", "tree_equal=false"), ("FINISHED", "interrupted")):
            with self.subTest(change=new), self.assertRaises(ValueError):
                check("smoke", sample().replace(old, new))

    def test_missing_restore(self):
        with self.assertRaises(ValueError):
            check("mutation-fuzz-571", sample().replace("smoke", "mutation-fuzz-571"))


if __name__ == "__main__":
    unittest.main()
