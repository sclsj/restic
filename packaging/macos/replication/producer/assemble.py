"""Build a hosted-only probe from an exact, pinned earlier ASR harness.
Reuse all source UUID, image and single-volume destination safety checks."""
import os
from pathlib import Path
assert os.environ["RUNNER_ENVIRONMENT"]=="github-hosted"
soak = os.environ["GITHUB_REF"] == "refs/heads/test/apfs-producer-soak-20261228"
assert soak or os.environ["GITHUB_REF"]=="refs/heads/test/apfs-replication-coverage-20261227"
m=Path("packaging/macos")
asr=(m/"tm-replication/probe.py").read_text().split("def compare(")[0]
wire=(m/"tm-stream/probe.py").read_text().split("import uuid\n",1)[1].split("def fsid(")[0]
wire=wire.replace('print("HEADER", header[:57].hex(), "UUID offsets", header.find(old), header.find(new))','print("ENDPOINT_MATCH",header[25:57]==old+new)')
wire=wire.replace("self.owner_stream = {}", "self.owner_stream = {}\n        self.forks={}\n        self.drop_forks=set()")
wire=wire.replace("                if kind == 3:",r"""                if kind == 4 and k>10:
                    start=pos+(5 if op==7 else 3)
                    name=bytes(buf[start+10:start+k])
                    if name==b"com.apple.ResourceFork\0":
                        self.drop_forks.add(oid)
                        if op==7 and v>=12 and struct.unpack_from("<H",buf,start+k)[0]&1:
                            self.forks[oid]=struct.unpack_from("<Q",buf,start+k+4)[0]
                if kind == 3:""")
wire=wire.replace('print("UNKNOWN", self.n+pos, op, self.counts, buf[pos:pos+24].hex())','print("UNKNOWN", self.n+pos, op, self.counts)')
wire=wire.replace('self.tail[:21].hex()', 'bool(self.tail)')
assert "self.forks[oid]" in wire
if soak:
    asr = (asr[:asr.index('run("hdiutil", "create"')] + asr[asr.index('def inventory('):asr.index('def transfer(')]
           + asr[asr.index('def native('):asr.index('def block_map(')])
    assert '"/usr/sbin/asr"' not in asr and '"hdiutil"' not in asr
    probe = "soak.py"
else:
    asr=asr.replace("timeout=180","timeout=21000").replace("elapsed > 180","elapsed > 21000")
    probe = "contrast.py"
(m/"tm-replication"/probe).write_text(asr+"\nimport uuid\n"+wire+"\n"+Path(__file__).with_name(probe).read_text())
