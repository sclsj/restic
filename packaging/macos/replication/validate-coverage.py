"""Validate retained synthetic evidence. Does not run any macOS operation."""
from pathlib import Path
import re

assert __debug__
root = Path(__file__).with_name("coverage-evidence")
for job, build, n, kind in (
    (161368223566, "24H241", 8, "compare"), (161368223181, "25G342", 8, "compare"),
    (161416526831, "24H241", 4, "independent"), (161416526543, "25G342", 4, "independent"),
    (161476148768, "24H241", 6, "prefix"), (161476148465, "25G342", 6, "prefix"),
):
    s = (root / f"{job}.txt").read_text()
    assert re.search(r"^BuildVersion:\s*" + build + "$",s,re.M)
    labels = "ABCDEFGHIJKLMNOPQRSTUVWXY"[:n+1]
    assert re.findall(r"^ADVANCED (\w)$",s,re.M) == list(labels)
    assert ("CHAIN_OK" in s) == (kind!="prefix")
    assert ("--- PASS: TestShadowChain" in s) == (kind!="prefix")
    assert "REJECTED phase=" not in s
    assert len(re.findall("^RESTORE ",s,re.M)) == n*2
    trees = []
    for letter in labels[1:]:
        block = s.split("ADVANCED "+chr(ord(letter)-1)+"\n")[1].split("ADVANCED "+letter+"\n")[0]
        assert "ROLLBACK_OK chain-"+letter in block
        assert len(re.findall("^DARWIN_METADATA_OK ",block,re.M)) == 2
        for mode in ("forced","indexed"):
            assert re.search("^RESTORE "+mode+r" entries \d+ byte_or_link_diff 0 metadata_or_other_diff 0 versus_forced 0 ",block,re.M)
        trees.append(re.search("^CHAIN phase=chain-"+letter+r" .* tree=([a-f0-9]{64})$",block,re.M)[1])
        if kind=="compare":
            raw = re.search(r"mode=raw rejected=(true|false) differences=(\d+)",block)
            count = {"C":4,"E":3,"I":4}.get(letter,0)
            assert int(raw[2])==count and (raw[1]=="true")==bool(count)
            assert "mode=learned rejected=false differences=0 " in block
        if letter=="C":
            assert ("dirs=12 listed=234" if kind=="prefix" else "dirs=11 listed=217") in block
    if n>=6:
        assert trees[4]==trees[5]
    print(job,build,kind,"increments",n,"restores",2*n,"complete",kind!="prefix")
for job, total in ((161165025598,706),(161165026013,664)):
    s = (root / f"{job}.txt").read_text()
    assert len(re.findall("^SCAN .* nm_rc 0 otool_rc 0 ",s,re.M)) == 19
    assert sum(map(int,re.findall(r"^(?:CALL|TAIL_BRANCH) \S+ \S+ (\d+) ",s,re.M))) == total
    assert "SCAN_OK "+str(total) in s
    assert "CALL /usr/sbin/asr _APFSStreamCreateRead " in s
    assert not re.search(r"^\S+ \S+/backupd _APFSStream",s,re.M)
    print(job,"selected branch sites",total)
