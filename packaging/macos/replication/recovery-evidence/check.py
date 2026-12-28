"""Validate the retained runner receipts without APFS, payloads or a Mac."""
from pathlib import Path
import re

assert __debug__
here = Path(__file__).resolve().parent
for job, build, crash in [
    (161794464474, "24H241", False),
    (161794464203, "25G342", False),
    (161801822679, "24H241", True),
    (161801822824, "25G342", True),
]:
    text = (here / f"{job}.txt").read_text()
    def lines(expr, expected):
        values = re.findall("^" + expr, text, re.M)
        assert len(values) == expected, (job, expr, len(values), expected)
        return values
    lines(r"BuildVersion:\s+"+build+"$", 1)
    for name in ("TestKill", "TestBinding", "TestDamage", "TestShadowChain"):
        lines("--- PASS: "+name+r" \(", 1)
    lines(r"CHAIN_OK$", 1)
    lines("PUBLICATION_FAILED previous_generation_verified=true", 1)
    lines("PRESEAL_REJECT .*fault=(alias|watch|fork) ", 3)
    n=5 if crash else 9
    lines(r"RESTORE \w+ entries \d+ byte_or_link_diff 0 metadata_or_other_diff 0 versus_forced 0 \[\]$", n)
    lines(r"DARWIN_METADATA_OK \d+ entries", n)
    lines(r"PRESERVATION \w+ unexpected_relative 0 symlink_time_only 0$", n)
    for phase in ("B" if crash else "BCDE"):
        p="phase=chain-"+phase
        count, unique=lines(r"ACCOUNTED "+p+r" receipts=(\d+) unique=(\d+)",1)[0]
        assert count==unique and int(count)>0
        tree=lines("PENDING "+p+r" tree=([0-9a-f]{64}) published=",1)[0]
        assert lines("CHAIN "+p+r" .* tree=([0-9a-f]{64})",1)==[tree]
        if phase=="C":
            assert lines(r"REBASE parent=A damaged=B endpoint=C .* tree=([0-9a-f]{64})",1)==[tree]
        if crash:
            for stage in ("pack","before","after"):
                lines(r"DEATH_POINT "+stage+"$",1)
                status="true" if stage=="after" else "false"
                assert lines(r"RESTART_VERIFIED stage="+stage+" already_published="+status+r" snapshots=2 tree=([0-9a-f]{64})",1)==[tree]
    if not crash:
        lines("ACCOUNT_REJECT decoded_id=true missing_path=true",1)
        lines(r"OMISSION phase=chain-C lost=1 was_marked=true now_marked=false differences=1 sample=\[/src/quiet-15/name-0\] published=false",1)
        lines("REBASE_RESTORED parent=A endpoint=C",1)
    print("verified",job,build,"crash" if crash else "chain","restores",n)
