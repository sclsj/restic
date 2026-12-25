"""Extract synthetic comparison results without copying machine names or source paths."""
from collections import Counter
import hashlib
import re
import sys

lines = [re.sub(r"^\S+Z ", "", s.rstrip()) for s in sys.stdin]
for s in lines:
    if s.startswith(("BuildVersion:", "COUNTS ", "SOURCE {", "CAPTURE {", "REPLICA ", "RETAINED ",
                     "NATIVE_CONTROL ", "MANIFEST ", "DIFF ", "SILENT_CONTROL ", "STRICT_RESULT ",
                     "ENDPOINTS_RECHECKED ", "IDLE_", "SHARED_BLOCKS ", "NO_MAP ", "ASR ", "TM_DIRECT ",
                     "TM_RESTORE ", "TM_FIELDS ", "RESTORE_VS_STORED ", "VERIFIED_STALE ", "UNVERIFIED ")):
        print(s)
    if s.startswith("BOUND "):
        print(*s.split()[:4], s.split()[4].split("/")[-3])
    if s.startswith("BEGIN_ASR "):
        print(*s.split()[:2], re.findall(r"--(?:useReplication|fromSnapshot|toSnapshot)|[A-F0-9-]{36}", s))
    if re.search(r"^\s*\d+\s+(maximum resident set size|peak memory footprint)$",s):
        print(s.strip())
    if "EventDatabase:" in s and "strategy:" in s:
        print(s[s.index("EventDatabase:"):])
    if "Using FSEvents for source:" in s and "TMProbeSource" in s:
        print("Using FSEvents for source TMProbeSource")
    if "Doing secondary scan of nodes needing deep traversal (TMProbeSource)" in s:
        print("Secondary scan of TMProbeSource")
    if s.startswith(("CONTENT ", "TM_CONTENT ")) and any(k in s for k in ("sqlite/", "control-gap/", "sparse-punch")):
        print(s)


def category(name):
    for prefix in ("map-", "flush-", "name-", "random-", "sparse-punch-", "restored-mtime-"):
        if name.startswith(prefix):
            return prefix[:-1]
    return name


for label, pattern in (
        ("restore_mismatch", r"^TM_CONTENT (.+) False$"),
        ("backup_matches_good_A", r"^DIRECT_MISMATCH (.+) matches_good_A True$"),
        ("silent_replicated", r"^CONTENT (.+) absent True same_stat True replicated True$")):
    names = sorted(m[1] for s in lines if (m := re.match(pattern, s)))
    by_kind = Counter(map(category, names))
    if by_kind:
        print(label, sum(by_kind.values()), dict(sorted(by_kind.items())))
        print("paths_sha256", hashlib.sha256("\n".join(names).encode()).hexdigest())
