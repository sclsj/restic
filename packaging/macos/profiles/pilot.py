"""Check the entire CLI and verification path before generating millions of files."""
import os
from pathlib import Path
import tempfile

from volume import Campaign, clone

assert os.getenv("RESTIC_EPHEMERAL_MAC") == "1" and os.getenv("GITHUB_ACTIONS") == "true"
runner = Path(os.environ["RUNNER_TEMP"]).resolve()
out = runner/"profiles"/"pilot"
out.mkdir(parents=True)
os.chdir(tempfile.mkdtemp(dir="/private/tmp",prefix="measured-"))
os.environ["MEASURED_TRIALS"] = "1-live-daemon,1-disk-history,1-scan,1-snapshot-diff"
job = Campaign(runner, out, "pilot", 5, 5, {}, {}, pilot=True)
os.makedirs("src/quiet/empty")
Path("src/blob").write_bytes(b"abc"*10000)
clone("src/blob","src/copy")
os.link("src/blob","src/alias")
os.symlink("broken","src/symlink")
Path("src/quiet/empty-file").touch()
with open("src/image","xb") as f:
    f.seek(32<<20)
    f.write(b"x")


def stats():
    return {"bytes":sum(os.stat(p).st_size for p in ("src/blob","src/alias","src/copy","src/image"))}


def mutate():
    with open("src/copy","ab") as f:
        f.write(b"y")
    with open("src/image","r+b") as f:
        f.seek(1<<20)
        f.write(b"new")
    Path("src/blob").write_bytes(b"xyz"*10000)


job.compare({}, {"logical_before":stats()}, mutate, lambda: {"logical_after":stats()})
