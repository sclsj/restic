"""Generate a counters-only Go overlay for the disposable macOS CLI trials.

Run from the repository root in Actions. Build ./cmd/restic with
-overlay="$RUNNER_TEMP/overlay.json". No tracked Go source is rewritten.
All match points must be unique so drift fails the job before fixture setup.
"""
import json
import os
from pathlib import Path
import sys
import tempfile

if sys.platform != "darwin" or os.getenv("GITHUB_ACTIONS") != "true":
    raise SystemExit("requires hosted macOS CI")

runner = Path(os.environ["RUNNER_TEMP"]).resolve()
out = Path(tempfile.mkdtemp(dir=runner, prefix="profile-overlay-"))
files = {}


def edit(name, before, after):
    path = Path(name).resolve()
    if path not in files:
        files[path] = path.read_text()
    text = files[path]
    if text.count(before) != 1:
        raise RuntimeError(f"expected one match in {name}: {before!r}")
    files[path] = text.replace(before, after)


def after(name, marker, code):
    edit(name, marker, marker+"\n"+code)


# Use an existing leaf package, avoiding changes to the dependency graph
# beyond imports of debug and standard library packages. Each CLI process
# executes one command, so these counters need no reset or synchronization
# with the next trial.
debug = "internal/debug/debug.go"
after(debug, "import (", '"io"\n"sync/atomic"')
files[Path(debug).resolve()] += """
var Measured struct {
    Opens, Lstats, MetadataPaths, DiffOpens, Starts atomic.Uint64
    ChunkBytes, CloneBytes, DiffBytes atomic.Uint64
    Loads, Received, Saves, Sent atomic.Uint64
}

type MeasuredLoad struct{}

func (MeasuredLoad) Write(p []byte) (int, error) {
    Measured.Received.Add(uint64(len(p)))
    return len(p), nil
}

func MeasuredReadFull(r io.Reader, p []byte, dest *atomic.Uint64) (int, error) {
    n, err := io.ReadFull(r, p)
    dest.Add(uint64(n))
    return n, err
}
"""

snapshot = "internal/apfs/snapshot_darwin.go"
for signature, field in [
    ("OpenFile(name string, flag int, metadataOnly bool) (fs.File, error)", "Opens"),
    ("Lstat(name string) (*fs.ExtendedFileInfo, error)", "Lstats"),
    ("MetadataPath(name string) (string,error)", "MetadataPaths"),
]:
    after(snapshot, "func (s *SnapshotFS) "+signature+" {", f"debug.Measured.{field}.Add(1)")

after("internal/archiver/archiver.go", "arch.StartFile(snPath)", "debug.Measured.Starts.Add(1)")
after("internal/archiver/file_saver.go", "n, err := io.ReadFull(rd, s.readBuf)",
      "debug.Measured.ChunkBytes.Add(uint64(n))")

# The chunk reader sees dense bytes and allocated sparse extents. Verified
# clone hits and snapshot comparisons have separate readers. Count both
# sides of a comparison and include any retry following a failed hint.
clone = "internal/apfs/extents_common.go"
diff = "internal/apfs/snapshot_diff.go"
for name in (clone, diff):
    after(name, "import (", '"github.com/restic/restic/internal/debug"')
edit(clone, "io.ReadFull(r,buf[:n])", "debug.MeasuredReadFull(r,buf[:n],&debug.Measured.CloneBytes)")
after(diff, "b,be:=newer.OpenFile(p,fs.O_NOFOLLOW,true)", "debug.Measured.DiffOpens.Add(2)")
for side in ("a", "b"):
    args = f"{side},{side}b[:n]"
    edit(diff, f"io.ReadFull({args})", f"debug.MeasuredReadFull({args},&debug.Measured.DiffBytes)")
after(diff, "bn,be:=b.ReadAt(bb[:n],off)", "debug.Measured.DiffBytes.Add(uint64(an+bn))")
edit(diff, "if n,err:=r.Read(one[:]);n!=0||err!=io.EOF",
     "n,err:=r.Read(one[:]);debug.Measured.DiffBytes.Add(uint64(n));if n!=0||err!=io.EOF")

backend = "internal/backend/local/local.go"
after(backend, "func (b *Local) Save(_ context.Context, h backend.Handle, rd backend.RewindReader) (err error) {",
      "debug.Measured.Saves.Add(1)")
after(backend, "wbytes, err := io.Copy(f, rd)", "debug.Measured.Sent.Add(uint64(wbytes))")
edit(backend, "return util.DefaultLoad(ctx, h, length, offset, b.openReader, fn)", """
    debug.Measured.Loads.Add(1)
    return util.DefaultLoad(ctx, h, length, offset, b.openReader, func(r io.Reader) error {
        return fn(io.TeeReader(r, debug.MeasuredLoad{}))
    })""")

# Collect cache statistics while the repository is open. Emit once, after
# runBackup and all deferred cleanup have completed, only on CLI success.
cmd = "cmd/restic/cmd_backup.go"
edit(cmd, "// Return error if any\n\treturn werr", """
    if werr == nil {
        if referenceCache != nil {
            measuredCLI["ref_hits"], measuredCLI["ref_misses"] = referenceCache.Stats()
        }
        measuredCLI["tree_hits"], measuredCLI["tree_misses"], measuredCLI["tree_bytes"], _ = repo.BackupTreeCacheStats()
        measuredCLI["summary_hits"], measuredCLI["summary_misses"] = repo.BackupSummaryCacheStats()
    }
    return werr""")
call = "runBackup(cmd.Context(), opts, *globalOptions, globalOptions.Term, args)"
edit(cmd, "return "+call, "err := "+call+"""
            if err == nil {
                emitMeasuredCLI()
            }
            return err""")
files[Path(cmd).resolve()] += r"""
var measuredCLI = map[string]uint64{"ref_hits": 0, "ref_misses": 0}

func emitMeasuredCLI() {
    m := &debug.Measured
    measuredCLI["opens"] = m.Opens.Load()
    measuredCLI["lstats"] = m.Lstats.Load()
    measuredCLI["metadata_paths"] = m.MetadataPaths.Load()
    measuredCLI["diff_opens"] = m.DiffOpens.Load()
    measuredCLI["reads"] = m.Starts.Load()
    measuredCLI["chunk_bytes"] = m.ChunkBytes.Load()
    measuredCLI["clone_verify_bytes"] = m.CloneBytes.Load()
    measuredCLI["diff_bytes"] = m.DiffBytes.Load()
    measuredCLI["source_bytes"] = m.ChunkBytes.Load()+m.CloneBytes.Load()+m.DiffBytes.Load()
    measuredCLI["gets"] = m.Loads.Load()
    measuredCLI["received"] = m.Received.Load()
    measuredCLI["puts"] = m.Saves.Load()
    measuredCLI["sent"] = m.Sent.Load()
    raw, err := json.Marshal(measuredCLI)
    if err != nil { panic(err) }
    fmt.Fprintf(os.Stderr, "MEASURED_CLI %s\n", raw)
}
"""

replacements = {}
for path, source in files.items():
    target = out / path.relative_to(Path.cwd().resolve())
    target.parent.mkdir(parents=True, exist_ok=True)
    target.write_text(source)
    replacements[str(path)] = str(target)
(runner / "overlay.json").write_text(json.dumps({"Replace": replacements}, indent=2))
print("Prepared Go overlay for", len(replacements), "files")
