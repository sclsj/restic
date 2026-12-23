"""Inject an inventory result only in the disposable Actions test binary."""
import json
import os
from pathlib import Path

assert __debug__ and os.environ["GITHUB_ACTIONS"] == "true"
dest = Path(os.environ["RUNNER_TEMP"])
replacements = {}


def overlay(filename, pairs):
    source = Path(filename).resolve()
    content = source.read_text()
    for key, replacement in pairs:
        assert content.count(key) == 1, key
        content = content.replace(key, replacement)
    result = dest/source.name
    result.write_text(content)
    replacements[str(source)] = str(result)


key = "if err := verifyPersistentSnapshot(ids, h.Name, h.UUID); err != nil {"
overlay("internal/apfs/validate_source_darwin.go", [
    ('"fmt"', '"fmt"\n\t"os"'),
    (key, '''if target := os.Getenv("SIMULATE_LOSS"); target == h.Name {
        fmt.Println("INJECTED inventory loss", target)
        delete(ids, h.Name)
    }
    ''' + key),
])
overlay("cmd/restic/cmd_backup.go", [
    ("snapshotOpts.ValidateSource = apfsHandle.ValidateSource", '''if os.Getenv("SIMULATE_LOSS") == "active" {
        if err := os.Setenv("SIMULATE_LOSS", apfsHandle.Name); err != nil { panic(err) }
    }
    snapshotOpts.ValidateSource = apfsHandle.ValidateSource'''),
    ("arch.StartFile = progressReporter.StartFile", '''arch.StartFile = func(name string) {
        fmt.Println("SOURCE_READ", filepath.Base(name))
        progressReporter.StartFile(name)
    }'''),
])
(dest/"retention.json").write_text(json.dumps({"Replace": replacements}))
