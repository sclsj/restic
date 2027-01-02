from pathlib import Path
import os
assert __debug__ and os.getenv("RUNNER_ENVIRONMENT")=="github-hosted"
p=Path("cmd/streamcost/main.go")
s=p.read_text()
anchor='if eq&&x.Nlink==1&&hit {'
assert s.count(anchor)==1
s=s.replace(anchor,'if eq&&x.Nlink==1&&scope{consider(rel,x,y,sid,hit,kind,parent,filepath.Base(rel))}\n  '+anchor)
s=s.replace(' for k,v:=range totals',' bench("access",access);bench("watch",watch)\n for k,v:=range totals')
p.write_text(s)
