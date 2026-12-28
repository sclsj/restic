"""Assemble only the source-side probe in an ephemeral checkout."""
from pathlib import Path
import os
assert os.environ["RUNNER_ENVIRONMENT"]=="github-hosted" and os.environ["GITHUB_REF"]=="refs/heads/test/apfs-replication-coverage-20261227"
here=Path(__file__).parent
m=Path("packaging/macos")
exec((here/"assemble.py").read_text())
p=m/"tm-replication/contrast.py"
init=p.read_text()
# Exclude every destination operation and the first probe's partial byte model.
body=init[:init.index('run("hdiutil", "create"')]+init[init.index("def inventory("):init.index("def transfer(")]+init[init.index("def native("):init.index("seed=decode(")]
body=body.replace("self.owner_stream = {}", "self.owner_stream = {}\n        self.catalog=[]")
body=body.replace("                self.ids.add(oid)", """                self.ids.add(oid)
                head=pos+(5 if op==7 else 3)
                if kind in (3,4,9):
                    self.catalog.append((kind,oid,bytes(buf[head+8:head+k]),bytes(buf[head+k:head+k+v]) if op==7 else None))""")
# Defer every source manifest read until the four independent models are sealed.
body=body.replace('frozen={k:manifest(v/"src") for k,v in views.items()}','')
assert "hdiutil" not in body and "self.catalog.append" in body
p.write_text(body+(here/"catalog.py").read_text())
