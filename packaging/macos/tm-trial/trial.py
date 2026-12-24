"""Only GitHub-hosted disposable VMs with fresh, isolated disk images."""
import datetime
import json
import os
from pathlib import Path
import plistlib
import re
import subprocess as sp
import sys

if not (__debug__ and sys.platform == "darwin" and os.geteuid() == 0 and
        os.getenv("RUNNER_ENVIRONMENT") == "github-hosted" and os.getenv("GITHUB_ACTIONS") == "true"
        and os.getenv("RESTIC_EPHEMERAL_MAC") == "1"):
    sys.exit("Hosted only")
lab = Path(os.environ["RUNNER_TEMP"])
profiles = Path(__file__).resolve().parents[1] / "profiles"
sys.path.insert(0, str(profiles))
import mutations

source, target = (Path("/Volumes") / ("TMProbe" + x) for x in ("Source", "Target"))
out = lab / "native-results"
out.mkdir()
tm = "/usr/bin/tmutil"


def command(*args):
    print("PROBE", *args, flush=True)
    return sp.check_output(args, stderr=sp.STDOUT, timeout=480)


def require(ok, reason):
    if not ok:
        sys.exit("UNVERIFIED " + reason)


def isolated():
    for p in ("/", "/System/Volumes/Data", "/Users", lab):
        require(b"[Excluded]" in command(tm, "isexcluded", p), "non-synthetic source eligible")
    require(b"[Included]" in command(tm, "isexcluded", source), "image unavailable as source")
    for p in Path("/Volumes").iterdir():
        if p not in (source, target) and not p.is_symlink():
            require(b"[Excluded]" in command(tm, "isexcluded", p), "other eligible volume")


def inventory():
    info = plistlib.loads(command("diskutil", "apfs", "listSnapshots", "-plist", source))
    return {row["SnapshotUUID"]: row for row in info.get("Snapshots", [])}


def backup():
    isolated()
    require(b"[Included]" in command(tm, "isexcluded", source/"src"), "fixture excluded")
    before = inventory()
    print("START", datetime.datetime.now().astimezone().isoformat(), flush=True)
    print(command(tm, "startbackup", "-b", "-d", dest).decode())
    after = inventory()
    added = [after[k] for k in after.keys()-before.keys() if after[k]["SnapshotName"].startswith("com.apple.TimeMachine.")]
    require(len(added) == 1, "ambiguous or missing retained source snapshot")
    snap = added[0]
    print("SOURCE", snap)
    latest = Path(command(tm, "latestbackup", "-m").decode().strip())
    require(latest.is_absolute() and latest.is_dir(), "missing mounted backup")
    stamp = re.search(r"\d{4}-\d{2}-\d{2}-\d{6}", snap["SnapshotName"])
    require(stamp and stamp.group() in str(latest), "source and destination dates not bound")
    candidates = [p for p in latest.glob("*/src") if (p/"control-quiet/data").is_file()]
    require(len(candidates) == 1, "no unique synthetic tree in this backup")
    return snap, candidates[0]


def compare(scenario, a, b):
    require(a[0]["SnapshotXID"] < b[0]["SnapshotXID"] and a[1] != b[1], "no distinct incremental")
    view, restored = lab/"pin", lab/"restored"
    view.mkdir()
    command("/sbin/mount_apfs", "-o", "ro,nobrowse", "-s", b[0]["SnapshotName"], source, view)
    try:
        require(os.statvfs(view).f_flag & os.ST_RDONLY, "writable view")
        require(inventory().get(b[0]["SnapshotUUID"]) == b[0], "source changed")
        command(tm, "restore", b[1], restored)
        # Use the manifest routines only, without the restic forced-restore comparison.
        script = (profiles/"verify_mutations.py").read_text().split("expected=manifest(a)")[0]
        sys.argv = ["verify", view/"src", restored, "tm"]
        scope = {}
        exec(compile(script, "manifest", "exec"), scope)
        left, right = map(scope["manifest"], [view/"src", restored])
        diff = scope["check"](left, right)
        require(inventory().get(b[0]["SnapshotUUID"]) == b[0], "source lost")
        print("TM_RESTORE", len(left), len(right), len(diff))
        for name, keys in diff.items():
            print("TM_DIFF", json.dumps(name), keys)
        require(not diff, "restore mismatches, see fields")
    finally:
        command("/sbin/umount", view)


try:
    for root in (source, target):
        require(root.is_mount() and not root.is_symlink(), "images not mounted as expected")
    require(len({x.stat().st_dev for x in (source, target, lab)}) == 3, "unisolated volumes")
    info = sp.run([tm, "destinationinfo"], capture_output=True, text=True)
    require("No destinations configured" in info.stdout + info.stderr, "cannot prove fresh configuration")
    command(tm, "setdestination", "-a", target)
    configured = command(tm, "destinationinfo").decode()
    print(configured)
    matching = re.findall(r"(?m)^\s*ID\s*:\s*([A-Fa-f0-9-]{36})\s*$", configured)
    require(len(matching) == 1 and str(target) in configured, "unexpected destination")
    dest = matching[0]
    command(tm, "addexclusion", "-v", "/System/Volumes/Data")
    if b"[Excluded]" in command(tm, "isexcluded", source):
        command(tm, "removeexclusion", "-v", source)
    isolated()
    os.chdir(source)
    # Omit restic's process sampler in the Time Machine control.
    class NoSampling:
        def region_query(self, *args): return 0
        use_maximum = writable_fds = regions = region_query
    mutations.run("mutation-fuzz-9127", backup, compare, NoSampling(), out)
except sp.CalledProcessError as e:
    print("UNVERIFIED", e.returncode, e.output.decode(errors="replace"))
    raise
