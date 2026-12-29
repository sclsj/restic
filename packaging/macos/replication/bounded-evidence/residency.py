"""Add Linux-only telemetry to the existing test inside the disposable checkout."""
import os
from pathlib import Path

assert os.environ["RUNNER_ENVIRONMENT"] == "github-hosted"
assert os.environ["GITHUB_REPOSITORY"] == "sclsj/restic"
target = Path("internal/archiver/indexed_replication_batch_test.go")
src = target.read_text()
for stage, needle in [
    ("build", "if err:=p.tx.Commit();"),
    ("verify", "return nil\n\t})"),
]:
    assert src.count(needle) == 1
    src = src.replace(needle, 'residency("' + stage + '")\n\t' + needle)
target.write_text(src + r"""
func residency(stage string) {
    b, err := os.ReadFile("/proc/self/status")
    if err != nil { panic(err) }
    for _, row := range strings.Split(string(b), "\n") {
        if strings.HasPrefix(row,"VmRSS:") || strings.HasPrefix(row,"VmHWM:") || strings.HasPrefix(row,"Rss") {
            fmt.Println("RESIDENCY",stage,strings.Join(strings.Fields(row)," "))
        }
    }
}
""")
