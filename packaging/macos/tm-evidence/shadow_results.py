"""Reduce a single completed shadow run from GitHub's job log, without host paths."""
from decimal import Decimal
import re
import sys

if not __debug__:
    sys.exit("Enable assertions")
lines = [re.sub(r"^\S+Z ", "", s.rstrip()) for s in sys.stdin]


def one(pattern):
    found = [m for s in lines if (m := re.search(pattern, s))]
    assert len(found) == 1, (pattern, len(found))
    return found[0]


def metric(mode, title):
    raw = one(r"\b"+title+" mode="+re.escape(mode)+r" (.*)")[1]
    return dict(re.findall(r"(\w+)=(\S+)", raw))


print(one(r"^BuildVersion:\s+(\w+)")[1])
native = Decimal(one(r"^NATIVE .*? ms=([0-9.]+) accepted=true")[1])
events = Decimal(one(r"^HISTORY .*method=device accepted=true .* ms=([0-9.]+)")[1])
diagnostic = Decimal(one(r"^LAB subprocess_including_oracle_ms=([0-9.]+)")[1])
print("native_ms", native, "device_ms", events, "planner_with_oracle_ms", diagnostic)
# Flush buffers can be duplicated by fork. Collapse only identical diagnostic rows.
seen = set()
for s in lines:
    if s.startswith(("PLAN ", "ORACLE ", "COVERAGE ", "QUIET_", "WITNESS ", "DENIED ",
                     "OPENBYID", "FIRMLINK ", "ALIAS ", "RAW ", "STRICT forced ")):
        if s not in seen:
            print(s)
            seen.add(s)
print("mode archive_ms sum_ms reads sent received disk cumulative_rss tree_equal byte_or_link_diff")
for mode in ("forced", "walk", "native", "native-raw", "device", "events-writers", "shadow"):
    row = metric(mode, "WORKLOAD")
    rss = metric(mode, "HIGHWATER")["process_rss_bytes"]
    result = one(r"^RESULT .* mode="+mode+r" .*tree_equal=(\w+)")[1]
    diff = one(r"^RESTORE "+mode+r" entries \d+ byte_or_link_diff (\d+)")[1]
    total = Decimal(row["ms"])
    if mode in {"native", "native-raw", "shadow"}:
        total += native
    elif mode in {"device", "events-writers"}:
        total += events
    if mode == "shadow":
        total += diagnostic
    print(mode, row["ms"], total, row["reads"], row["sent"], row["received"],
          row["disk"], rss, result, diff)
assert one(r"^FINISHED .*failed=(\w+)")[1] == "false"
