"""Reopen and check all mappings after each independent publication."""
from pathlib import Path
import os
lab=Path("candidate/packaging/macos/replication")
assert os.environ["RUNNER_ENVIRONMENT"]=="github-hosted" and os.environ["INDEX_CASE"]=="continuity"
# Run one entire six-stage cycle with the same source distribution.
p=lab/"indexed/setup.py"
s=p.read_text()
assert "else 24 if os.environ.get" in s and "elif n!=24:" in s
p.write_text(s.replace("else 24 if os.environ.get","else 6 if os.environ.get").replace("elif n!=24:",'elif os.environ.get("INDEX_LONG_CHAIN")!="yes":'))
exec((lab/"continuity-proof/setup.py").read_text())
change("checkpoint.sh","steps=24 restores=96","steps=6 restores=24")
change("standalone/run.go.txt",' "crypto/rand"',' "crypto/rand"\n "encoding/binary"\n "encoding/json"\n "strings"')
change("standalone/run.go.txt",'  matrixRestore(t,fb.root,oracle,b,"forced")','  verifyFrozenMapping(t,store,r,forced,b,next,oracle,label)\n  matrixRestore(t,fb.root,oracle,b,"forced")')
with (lab/"standalone/run.go.txt").open("a") as go:
    go.write("\n"+(lab/"map-audit/oracle.go.txt").read_text())

# On the second recovered working copy only, remove one real planned watch.
# Verify the pre-upload check rejects the damaged plan even on the quiet step.
change("standalone/run.go.txt","   workloadOK(t,abandoned.Rollback())",'''   workloadOK(t,again.checkIndexedPlan(ctx))
   key,_:=abandoned.Bucket(watchesBucket).Cursor().First()
   if len(key)==0||!again.marked[string(key)]{t.Fatal("no prior watch to challenge")}
   delete(again.marked,string(key))
   if again.checkIndexedPlan(ctx)==nil{t.Fatal("lost real watch accepted")}
   fmt.Println("PLAN_FAULT_REJECTED",label,"copy_only=true")
   workloadOK(t,abandoned.Rollback())''')
