"""Verify the retained receipts before packaging a particular source revision."""
from pathlib import Path
import re
import sys

if not __debug__:
    sys.exit("assertions must be enabled")

evidence = Path(sys.argv[1])
expect = {
    "split-map": ["seed","selective","selective","selective","selective"],
    "data-transition": ["rebuild","selective","selective","selective"],
    "mutations": ["seed","selective","selective"],
    "recovery": ["seed","selective","interrupted","rebuild","rebuild"],
    "lifecycle": ["seed","rebuild","selective","rebuild","rebuild"],
    "policy": ["seed","selective","selective","rebuild"],
    "forks": ["seed","selective","selective","selective"],
}
total = 0
for os,build in [("macos-15","24H241"),("macos-26","25G342")]:
    for case,modes in expect.items():
        report, = evidence.glob(f"indexed-process-{os}-{case}-*/process.log")
        raw = report.read_text()
        assert re.search(r"BuildVersion:\s*"+build+r"\b", raw), report
        assert f"COMPLETE {case} {len(modes)} pairs" in raw, report
        assert "no errors were found" in raw, report
        assert re.findall(r"^V3_BINARY ([a-f0-9]{64})$",raw,re.M) == [sys.argv[2]]
        if case=="data-transition":
            assert "V3_LOCAL_RCLONE stable2-parent" in raw and "V3_INCOMPATIBLE_WAL_REFUSED" in raw
            assert "TRANSITION ordinary parent retained, indexed rebuild verified" in raw
            assert "REFUSED data-transition exclude the entire cache directory" in raw
            assert "REFUSED data-transition explicitly exclude nested Data mount" in raw
            assert "missing or nonregular indexed head" in raw
            assert len(re.findall(r"^V3_STABLE2_RESTORE ",raw,re.M)) == len(modes)
            assert len(re.findall(r"^indexed mode=selective .*reused_dirs=[1-9]",raw,re.M)) == 3
        if case=="split-map":
            assert "SPLIT_SEED clones=48 outside_aliases=48 closed_descriptors=48" in raw
            assert "SPLIT_DONE stages=3 mappings=48 replacements=16" in raw
            assert re.findall(r"^SPLIT_WITNESS (\d+) verified 48$",raw,re.M)==list("12345")
            samples=re.findall(r"^FROZEN (\d+) metadata_equal_content_changed (\d+)$",raw,re.M)
            assert [i for i,n in samples]==list("12345") and any(int(n)>0 for i,n in samples if i in "234"),samples
        if case=="mutations":
            assert "MUTATIONS mutation-fuzz-9127 applied 722 attempted 723" in raw
            assert "UNSUPPORTED name-exchange [Errno 45]" in raw
            silent = re.search(r"FROZEN 2 metadata_equal_content_changed (\d+)",raw)
            assert silent and int(silent[1]) >= 26
        if case=="forks":
            assert "FORK_AB direct_dirs 1 control_dirs 129 matches 128" in raw
        if case=="lifecycle":
            assert "RETIRED dedicated source" in raw and "JSON_VERIFIED rebuild" in raw
            assert "missing from inventory" in raw and "missing or nonregular indexed head" in raw
        if case=="recovery":
            assert "LOCK rejected" in raw and "LOST_ACK verifying published snapshot independently" in raw
            assert "unexpected indexed image trailer" in raw
        # A JSON backup also prints a decoded block. Use the decoded lines
        # only, so structured diagnostics cannot count as additional runs.
        lines = [l.removeprefix("JSON_VERIFIED rebuild ") for l in raw.splitlines() if not l.startswith("{")]
        text = "\n".join(lines)
        observed = re.findall(r"^indexed mode=(\w+) ",text,re.M)
        assert observed == [m for m in modes if m!="interrupted"], (report,observed)
        assert text.count("indexed fallback:") == modes.count("rebuild"),report
        assert len(re.findall(r"^VERIFIED ",text,re.M)) == len(modes)*2
        assert len(re.findall(r"^SUMMARY ",text,re.M)) == len(modes)
        receipts = re.findall(r"^indexed committed parent=([a-f0-9]{64}) tree=([a-f0-9]{64}) source=(\S+) uuid=(\S+) image_bytes=\d+$",text,re.M)
        if case=="recovery":
            missing, = re.findall(r"^LAB_AMBIGUOUS (\w+) (\w+) (\S+) (\S+)$",text,re.M)
            receipts.insert(2,missing)
        assert len(receipts)==len(modes), (report,receipts)
        assert len(set(x[0] for x in receipts))==len(modes)
        assert len(set(x[3] for x in receipts))==len(modes)-(case=="forks")
        if case=="forks":
            assert receipts[1][1:]==receipts[2][1:]
        for i,(ident,tree,source,uid) in enumerate(receipts,1):
            rows = re.findall(rf"^VERIFIED {case} {i} (repo|forced) entries (\d+) tree (\w+) uuid (\S+)$",text,re.M)
            assert [r[0] for r in rows]==["repo","forced"] and rows[0][1:]==rows[1][1:],(report,rows)
            assert int(rows[0][1])>0 and rows[0][2:]==(tree,uid), (report,rows)
            assert re.search(rf"^SUMMARY {case} {i} \d+ \d+$",text,re.M)
            if case=="data-transition":
                assert f"V3_STABLE2_RESTORE {i} {ident} {tree} {uid}" in raw.splitlines()
            print(build,case,i,modes[i-1],ident,tree,uid)
            total += 1
assert total==60
print("QUALIFIED",total,"paired publications",total*2,"checked restores plus 8 Stable 2 restores")
