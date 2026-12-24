"""Only GitHub-hosted disposable VMs with fresh, isolated disk images."""
import datetime
import secrets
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
    tag = secrets.token_hex(16)
    marker = source/"pass-id"
    marker.mkdir(exist_ok=True)
    (marker/"nonce").write_text(tag)
    before = inventory()
    print("START", datetime.datetime.now().astimezone().isoformat(), flush=True)
    print(command(tm, "startbackup", "-b", "-d", dest).decode())
    after = inventory()
    added = [after[k] for k in after.keys()-before.keys() if after[k]["SnapshotName"].startswith("com.apple.TimeMachine.")]
    require(len(added) == 1, "ambiguous or missing retained source snapshot")
    snap = added[0]
    print("SOURCE", snap)
    latest = Path(command(tm, "latestbackup", "-m", "-d", target).decode().strip())
    when = command(tm, "latestbackup", "-t", "-d", target).decode().strip()
    target_snaps = plistlib.loads(command("diskutil", "apfs", "listSnapshots", "-plist", target))
    print("DESTINATION", latest, when, target_snaps.get("Snapshots", []))
    require(latest.is_absolute() and latest.is_dir(), "missing mounted backup")
    stamp = re.search(r"\d{4}-\d{2}-\d{2}-\d{6}", snap["SnapshotName"])
    require(stamp and stamp.group() in when, "completed backup timestamp does not match source")
    print("ROOTS", [p.name for p in latest.iterdir()][:20])
    # A mounted latest path can be a stable alias or a container of dated backups.
    roots = [latest, latest/(when+".backup"), latest.parent] if latest.name == source.name else [latest, latest/(when+".backup")]
    roots += [p for p in latest.iterdir() if when in p.name and p.is_dir()]
    candidates = {p.resolve() for r in roots if r.is_dir() for p in r.glob("*/src")
                  if (p/"control-quiet/data").is_file() and
                  (p.parent/"pass-id/nonce").is_file() and
                  (p.parent/"pass-id/nonce").read_text() == tag}
    require(len(candidates) == 1, "no unique synthetic tree in this backup")
    tree, = candidates
    require(tree.stat().st_dev not in (source.stat().st_dev, lab.stat().st_dev), "wrong volume")
    print("BOUND", stamp.group(), snap["SnapshotUUID"], snap["SnapshotXID"], tree)
    return snap, tree, tag


def compare(scenario, a, b):
    require(a[0]["SnapshotXID"] < b[0]["SnapshotXID"] and a[0]["SnapshotUUID"] != b[0]["SnapshotUUID"] and a[2] != b[2], "no distinct incremental")
    view, restored = lab/"pin", lab/"restored"
    view.mkdir()
    command("/sbin/mount_apfs", "-o", "ro,nobrowse", "-s", b[0]["SnapshotName"], source, view)
    try:
        require(os.statvfs(view).f_flag & os.ST_RDONLY, "writable view")
        require(inventory().get(b[0]["SnapshotUUID"]) == b[0], "source changed")
        require((view/"pass-id/nonce").read_text() == b[2], "frozen marker mismatch")
        require((b[1].parent/"pass-id/nonce").read_text() == b[2], "destination marker mismatch")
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
        print("TM_FIELDS", {k:sum(k in v for v in diff.values()) for k in sorted(set().union(*diff.values()))})
        for name, row in left.items():
            if "content" in row and (name.startswith(("sqlite/", "sparse-punch", "flush-", "control-gap"))
                                     or "content" in diff.get(name, [])):
                print("TM_CONTENT", name, row["content"] == right.get(name, {}).get("content"))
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
