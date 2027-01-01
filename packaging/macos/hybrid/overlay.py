"""Build the pinned-pair experiment with a Go overlay. Never rewrite the checkout."""
import json
import sys
from pathlib import Path

lab = Path(__file__).resolve().parent
out = Path(sys.argv[1]).resolve()
out.mkdir(exist_ok=True)
replace = {}

def install(name, content):
    dst = out / Path(name).name
    dst.write_text(content)
    replace[str(Path(name).resolve())] = str(dst)

def patch(name, *pairs):
    source = Path(name).read_text()
    for before, after in pairs:
        assert source.count(before) == 1, (name, before)
        source = source.replace(before, after)
    install(name, source)

install("cmd/restic/hybrid_lab_darwin.go", (lab/"lab.go.txt").read_text())
patch("cmd/restic/cmd_backup.go",
      ("ExistingName:    resumeSnapName,", 'ExistingName:    os.Getenv("PAIR_NAME"),'),
      ("ExistingUUID:    resumeSnapUUID,", 'ExistingUUID:    os.Getenv("PAIR_UUID"), BorrowExisting: true,'),
      ("var native *nativeBackup", '''if os.Getenv("RESTIC_EPHEMERAL_MAC")!="1" || os.Getenv("RUNNER_ENVIRONMENT")!="github-hosted" || opts.Resume || apfsHandle==nil || apfsHandle.UUID!=os.Getenv("PAIR_UUID") || apfsHandle.Name!=os.Getenv("PAIR_NAME") || resumeSnapName!="" || resumeSnapUUID!="" || opts.APFSSnapshotVolume != apfs.DefaultDataVolume {
        return fmt.Errorf("unbound hosted comparison")
    }
    fmt.Println("PINNED_CONTROL",apfsHandle.Name,apfsHandle.UUID)
    defer apfs.PrintHybridProbe()
    var native *nativeBackup'''))
patch("cmd/restic/indexed_backup.go",
      ('s.policy.Static = static', '''s.scope += ":hybrid-fixture-v1"
    s.policy.TrackAliases = true
    s.policy.Static = static'''),
      ('if d == nil {', 'if d == nil && s.policy.Hybrid == nil {'),
      ('if err == nil {\n\t\t\tvar changes *apfs.ReplicationChanges', '''if err == nil && os.Getenv("HYBRID_INPUT")!="" {
            if err=s.hybridPlan(ctx,old,cur,volume);err==nil {err=validate(ctx)}
            if err==nil {err=prepare(nil)}
        } else if err == nil {
            var changes *apfs.ReplicationChanges'''),
      ('mode = "rebuild"', 'return zero,nil,fmt.Errorf("benchmark refuses fallback: %w",err)'),
      ('return zero,nil,fmt.Errorf("benchmark refuses fallback: %w",err)', 'if os.Getenv("RESTIC_EPHEMERAL_MAC")=="1" {return zero,nil,fmt.Errorf("benchmark refuses fallback: %w",err)}; mode="rebuild"'))
# Count the actual frozen filesystem operations, independent of the planner. This code observes requests only and never changes a return value.
patch("internal/apfs/snapshot_darwin.go",
      ('"sync"', '"sync"\n "sync/atomic"'),
      ('checked := &snapshotFile{deviceID:', 'probeOpen.Add(1); probeName(name); checked := &snapshotFile{deviceID:'),
      ('func (s *SnapshotFS) Lstat(name string) (*fs.ExtendedFileInfo, error) {', 'func (s *SnapshotFS) Lstat(name string) (*fs.ExtendedFileInfo, error) { probeStat.Add(1); probeName(name)'),
      ('type snapshotFile struct {', '''var probeOpen, probeStat, probeReadDir, probeEntries, probeCold atomic.Uint64
func probeName(name string) {
    if strings.Contains(name, "/_cold/") || strings.HasSuffix(name,"/_cold") { probeCold.Add(1) }
}
func PrintHybridProbe(){
    fmt.Printf("FS_PROBE opens=%d stats=%d readdir=%d entries=%d cold=%d\\n",probeOpen.Load(),probeStat.Load(),probeReadDir.Load(),probeEntries.Load(),probeCold.Load())
}
func (f *snapshotFile) Readdirnames(n int)([]string,error) {
    names,err:=f.File.Readdirnames(n)
    probeReadDir.Add(1)
    probeEntries.Add(uint64(len(names)))
    return names,err
}
type snapshotFile struct {'''))
(out/"overlay.json").write_text(json.dumps({"Replace":replace}, indent=2))
