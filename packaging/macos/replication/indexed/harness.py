"""Only the lab mount path and the test observer change after the CLI build."""
from pathlib import Path
import os
assert os.environ["RUNNER_ENVIRONMENT"]=="github-hosted" and os.environ["ROLLING_UUID"] and os.environ["SCENARIO"]=="chain"
native=Path("internal/apfs/native_diff_darwin.go")
s=native.read_text()
assert s.count("DefaultDataVolume")==3
native.write_text(s.replace("DefaultDataVolume",'"/Volumes/DeltaLabSource"'))
work=Path("internal/archiver/apfs_workload_darwin_test.go")
s=work.read_text()
anchor="if id.IsNull() || snap == nil {"
assert s.count(anchor)==1
s=s.replace(anchor,'''if opt.indexed!=nil && parent!=nil{
 if !id.IsNull()||snap==nil||snap.Tree==nil{t.Fatal("invalid held proposal")}
 t.Logf("HELD mode=%s phase=%s ms=%.3f cpu_ms=%.3f opens=%d reads=%d puts=%d sent=%d gets=%d received=%d",mode,phase,elapsed.Seconds()*1000,float64(cpu)/1e6,counted.opens.Load(),reads.Load(),b.uploads.Load(),b.uploaded.Load(),b.loads.Load(),b.loaded.Load())
 return snap,sum
}
'''+anchor)
# Match the mutation harness's include-all selection in every mode.
s=s.replace("arch.SelectByName = matrixSelection(t)","arch.SelectByName = func(string)bool{return true}")
work.write_text(s)
