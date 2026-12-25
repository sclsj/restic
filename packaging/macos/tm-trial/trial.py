"""Only GitHub-hosted disposable VMs with fresh, isolated disk images."""
import datetime
import hashlib
import stat
import unicodedata
import secrets
import json
import os
from pathlib import Path
import plistlib
import re
import subprocess as sp
import sys
import time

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


def inventory(volume=source):
    info = plistlib.loads(command("diskutil", "apfs", "listSnapshots", "-plist", volume))
    return {row["SnapshotUUID"]: row for row in info.get("Snapshots", [])}


def hashes(root):
    result = {}
    for p in root.rglob("*"):
        if stat.S_ISREG(p.lstat().st_mode):
            name = unicodedata.normalize("NFC", str(p.relative_to(root)))
            require(name not in result, "name collision")
            result[name] = hashlib.sha256(p.read_bytes()).hexdigest()
    return result


def backup():
    isolated()
    require(b"[Included]" in command(tm, "isexcluded", source/"src"), "fixture excluded")
    tag = secrets.token_hex(16)
    marker = source/"pass-id"
    marker.mkdir(exist_ok=True)
    (marker/"nonce").write_text(tag)
    (marker/tag).write_text(tag)
    before = inventory()
    dest_before = inventory(target)
    start = datetime.datetime.now().astimezone().replace(microsecond=0)
    print("START", start.isoformat(), flush=True)
    print(command(tm, "startbackup", "-b", "-d", dest).decode())
    end = datetime.datetime.now().astimezone()
    after = inventory()
    added = [after[k] for k in after.keys()-before.keys() if after[k]["SnapshotName"].startswith("com.apple.TimeMachine.")]
    require(len(added) == 1, "ambiguous or missing retained source snapshot")
    snap = added[0]
    print("SOURCE", snap)
    latest = Path(command(tm, "latestbackup", "-m", "-d", target).decode().strip())
    when = command(tm, "latestbackup", "-t", "-d", target).decode().strip()
    target_snaps = plistlib.loads(command("diskutil", "apfs", "listSnapshots", "-plist", target))
    print("DESTINATION", latest, when, target_snaps.get("Snapshots", []))
    require(latest.is_absolute(), "missing mounted path")
    stamp = re.search(r"\d{4}-\d{2}-\d{2}-\d{6}", snap["SnapshotName"])
    require(stamp and re.fullmatch(r"\d{4}-\d{2}-\d{2}-\d{6}", when) and
            latest.name == when+".backup", "unknown completion path")
    completed = [x for x in target_snaps.get("Snapshots", []) if x["SnapshotUUID"] not in dest_before
                 and x["SnapshotName"].endswith(".backup")]
    require(len(completed)==1 and completed[0]["SnapshotName"]=="com.apple.TimeMachine."+when+".backup",
            "ambiguous completed destination snapshot")
    # tmutil can return a mount path before it is visible. If necessary use the
    # unique new destination snapshot directly, read-only, in the excluded lab.
    for _ in range(10):
        try:
            latest.stat()
            break
        except OSError as exc:
            print("WAIT_MOUNT", exc.errno)
            time.sleep(1)
    else:
        dest_pin = lab/("target-"+tag)
        dest_pin.mkdir()
        command("/sbin/mount_apfs", "-o", "ro,nobrowse", "-s", completed[0]["SnapshotName"], target, dest_pin)
        require(dest_pin.is_mount() and os.statvfs(dest_pin).f_flag & os.ST_RDONLY, "unmounted target pin")
        print("PIN_ROOT", [p.name for p in dest_pin.iterdir()][:20])
        latest = dest_pin/(when+".backup")
    require(latest.is_dir() and os.statvfs(latest).f_flag & os.ST_RDONLY, "no read-only destination")
    require(inventory(target)[completed[0]["SnapshotUUID"]]["SnapshotXID"] == completed[0]["SnapshotXID"],
            "destination snapshot lost")
    # Source snapshots are named at capture. The destination is renamed at completion.
    # Require the precise source stable mount and the copy to its in-progress path.
    trace = command("/usr/bin/log", "show", "--last", "22m", "--info", "--style", "compact",
                    "--predicate", 'process == "backupd" AND eventMessage CONTAINS "TMProbeSource"').decode()
    window = [l for l in trace.splitlines() if re.match(r"^\d{4}-\d+-\d+ \d+:\d+:\d+", l)
              and start <= datetime.datetime.fromisoformat(l[:19]).astimezone() <= end]
    stable = [l for l in window if "Mounted stable snapshot:" in l and "source: TMProbeSource" in l]
    copies = [l for l in window if "Copying from source" in l and "/Volumes/TMProbeTarget/" in l
              and ".inprogress" in l]
    print("BIND_EVIDENCE", stamp.group(), when, stable, copies)
    require(len(stable)==len(copies)==1 and snap["SnapshotName"] in stable[0] and
            window.index(stable[0]) < window.index(copies[0]), "ambiguous source mount or copy")
    pin = lab/("pass-"+tag)
    pin.mkdir()
    command("/sbin/mount_apfs", "-o", "ro,nobrowse", "-s", snap["SnapshotName"], source, pin)
    try:
        require(pin.is_mount() and os.statvfs(pin).f_flag & os.ST_RDONLY and
                (pin/"pass-id/nonce").read_text() == tag, "source marker mismatch")
        frozen = hashes(pin/"src")
        require(inventory()[snap["SnapshotUUID"]]["SnapshotXID"] == snap["SnapshotXID"], "source lost")
    finally:
        command("/sbin/umount", pin)
    print("ROOTS", [p.name for p in latest.iterdir()][:20])
    candidates = {p.resolve() for p in latest.glob("*/src")
                  if (p/"control-quiet/data").is_file() and (p.parent/"pass-id"/tag).is_file() and
                  (p.parent/"pass-id/nonce").is_file() and
                  (p.parent/"pass-id/nonce").read_text() == tag}
    require(len(candidates) == 1, "no unique synthetic tree in this backup")
    tree, = candidates
    require(tree.stat().st_dev not in (source.stat().st_dev, lab.stat().st_dev), "wrong volume")
    print("BOUND", stamp.group(), snap["SnapshotUUID"], snap["SnapshotXID"], tree)
    saved = hashes(tree)
    print("TM_DIRECT", stamp.group(), "files", len(frozen), len(saved), "content_errors",
          sum(frozen[k] != saved[k] for k in frozen.keys() & saved.keys()),
          "missing", sorted(frozen.keys()-saved.keys())[:20], "extra", sorted(saved.keys()-frozen.keys())[:20])
    return snap, tree, tag, completed[0], frozen, saved


def compare(scenario, a, b):
    require(a[0]["SnapshotXID"] < b[0]["SnapshotXID"] and a[0]["SnapshotUUID"] != b[0]["SnapshotUUID"] and a[2] != b[2] and a[3]["SnapshotUUID"] != b[3]["SnapshotUUID"], "no distinct incremental")
    view, restored = lab/"pin", lab/"restored"
    view.mkdir()
    command("/sbin/mount_apfs", "-o", "ro,nobrowse", "-s", b[0]["SnapshotName"], source, view)
    try:
        require(os.statvfs(view).f_flag & os.ST_RDONLY, "writable view")
        require(inventory()[b[0]["SnapshotUUID"]]["SnapshotXID"] == b[0]["SnapshotXID"], "source changed")
        require((view/"pass-id/nonce").read_text() == b[2], "frozen marker mismatch")
        require((b[1].parent/"pass-id/nonce").read_text() == b[2], "destination marker mismatch")
        command(tm, "restore", b[1], restored)
        # Use the manifest routines only, without the restic forced-restore comparison.
        script = (profiles/"verify_mutations.py").read_text().split("expected=manifest(a)")[0]
        sys.argv = ["verify", view/"src", restored, "tm"]
        scope = {}
        exec(compile(script, "manifest", "exec"), scope)
        left, right = map(scope["manifest"], [view/"src", restored])
        require(b[4] == {n:v["content"] for n,v in left.items() if "content" in v}, "B reread changed")
        actual = {n:v["content"] for n,v in right.items() if "content" in v}
        print("RESTORE_VS_STORED", len(actual.keys() ^ b[5].keys()),
              sum(actual[n] != b[5][n] for n in actual.keys() & b[5].keys()))
        stale = []
        for n in sorted(a[4].keys() & a[5].keys() & b[4].keys() & b[5].keys()):
            if b[4][n] != b[5][n]:
                old = b[5][n] == a[5][n] == a[4][n]
                print("DIRECT_MISMATCH", n, "matches_good_A", old)
                if old: stale.append(n)
        print("VERIFIED_STALE", len(stale))
        diff = scope["check"](left, right)
        require(inventory()[b[0]["SnapshotUUID"]]["SnapshotXID"] == b[0]["SnapshotXID"], "source lost")
        require(inventory(target)[b[3]["SnapshotUUID"]]["SnapshotXID"] == b[3]["SnapshotXID"], "target lost")
        print("TM_RESTORE", len(left), len(right), len(diff))
        print("TM_FIELDS", {k:sum(k in v for v in diff.values()) for k in sorted(set().union(*diff.values()))})
        for name, row in left.items():
            if "content" in row and (name.startswith(("sqlite/", "sparse-punch", "flush-", "control-gap"))
                                     or "content" in diff.get(name, [])):
                print("TM_CONTENT", name, row["content"] == right.get(name, {}).get("content"))
        for name, keys in diff.items():
            if set(keys) - {"atime", "birth", "ctime", "mtime"}:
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
