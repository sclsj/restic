"""Compare system retention of disposable local snapshots. No deletion requests."""
import datetime
import json
import os
from pathlib import Path
import plistlib
import re
import shutil
import subprocess as sp
import sys
import tempfile
import time

if not (__debug__ and sys.platform == "darwin" and os.geteuid() == 0
        and os.environ.get("RESTIC_EPHEMERAL_MAC") == "1"
        and os.environ.get("GITHUB_ACTIONS") == "true"):
    raise SystemExit("disposable hosted Mac required")
minutes = int(sys.argv[1])
assert 1 <= minutes <= 145
volume = "/System/Volumes/Data"
root = Path(tempfile.mkdtemp(prefix="retention-", dir="/private/tmp"))
root.chmod(0o700)
marker = root/"marker"
start = time.monotonic()
tracked = {}
tm = re.compile(r"com\.apple\.TimeMachine\.\d{4}-\d\d-\d\d-\d{6}\.local")
predicate = ('(process IN {"backupd","backupd-helper","deleted","diskspaced"} OR '
             'subsystem CONTAINS[c] "apfs" OR process == "kernel") AND '
             '(eventMessage CONTAINS[c] "snapshot" OR eventMessage CONTAINS[c] "thinn")')
last_log = datetime.datetime.now()


def emit(event, **fields):
    print(json.dumps(dict(event=event, seconds=round(time.monotonic()-start, 2),
                          utc=datetime.datetime.now(datetime.timezone.utc).isoformat(), **fields)),
          flush=True)


def logs():
    # Never publish raw system logs. Retain timestamps, process, event categories
    # and links to fixture snapshots only. Log delivery may be incomplete.
    global last_log
    end = datetime.datetime.now()
    stamp = "%Y-%m-%d %H:%M:%S"
    try:
        r = sp.run(["/usr/bin/log", "show", "--info", "--style", "ndjson",
                    "--start", last_log.strftime(stamp), "--end", end.strftime(stamp),
                    "--predicate", predicate], capture_output=True, text=True, timeout=35)
        if r.returncode:
            emit("log-unavailable", status=r.returncode)
            return
        count = 0
        for line in r.stdout.splitlines():
            try:
                row = json.loads(line)
            except ValueError:
                continue
            msg = row.get("eventMessage") or ""
            hits = [v["label"] for uid, v in tracked.items()
                    if v["name"] in msg or uid.lower() in msg.lower()]
            words = [w for w in ("thinn", "purge", "unmount", "delete", "remove", "creat",
                                  "busy", "force", "rename", "pressure") if w in msg.lower()]
            if not hits and not words:
                continue
            process = Path(row.get("processImagePath") or "").name
            if process not in ("backupd", "backupd-helper", "deleted", "diskspaced", "kernel"):
                process = "other"
            count += 1
            if count <= 100:
                emit("system-event", at=row.get("timestamp"), process=process,
                     fixtures=hits, keywords=words)
        emit("log-window", matched=count, omitted=max(0, count-100))
    except sp.TimeoutExpired:
        emit("log-timeout")
    finally:
        last_log = end


def observe(stage):
    free = shutil.disk_usage(volume).free
    raw = sp.check_output(["/usr/sbin/diskutil", "apfs", "listSnapshots", "-plist", volume], timeout=45)
    rows = plistlib.loads(raw)["Snapshots"]
    by_id = {r["SnapshotUUID"]: r for r in rows}
    assert len(rows) == len(by_id)
    mounts = sp.check_output(["/sbin/mount"], text=True, timeout=10).splitlines()
    records = []
    for uid, v in tracked.items():
        row = by_id.get(uid)
        name = v["name"]
        state = ("same" if row and row["SnapshotName"] == name else "renamed" if row else
                 "uuid-mismatch" if any(r["SnapshotName"] == name for r in rows) else "missing")
        point = v["point"]
        mounted = any(line.startswith(name+"@") and " on "+str(point)+" (" in line for line in mounts)
        def read_test(fd):
            try:
                if fd is None:
                    return (point/marker.relative_to("/")).read_text() == v["label"]
                child = os.open(str(marker.relative_to("/")), os.O_RDONLY, dir_fd=fd)
                try:
                    return os.read(child, 128).decode() == v["label"]
                finally:
                    os.close(child)
            except OSError as exc:
                return "errno-"+str(exc.errno)
        records.append(dict(label=v["label"], uuid=uid, state=state, mounted=mounted,
                            age=round(time.monotonic()-v["created"], 2),
                            path_read=read_test(None), fd_read=read_test(v["fd"]) if v["fd"] is not None else None))
    inventory = [dict(name=r["SnapshotName"], uuid=uid, xid=r["SnapshotXID"],
                      purgeable=r.get("Purgeable", r.get("SnapshotPurgeable")),
                      mounted=any(line.startswith(r["SnapshotName"]+"@") for line in mounts))
                 for uid, r in by_id.items() if tm.fullmatch(r["SnapshotName"])]
    emit("inventory", stage=stage, free_bytes=free, count=len(rows), snapshots=inventory, tracked=records)
    if free < 12 * (1 << 30):
        raise RuntimeError("stopping before disk pressure")
    return by_id


def create(label, mode):
    marker.write_text(label)
    os.sync()
    before = observe("before-"+label)
    proc = sp.run(["/usr/bin/tmutil", "localsnapshot"], capture_output=True, text=True, timeout=120)
    after = observe("after-"+label)
    assert proc.returncode == 0, proc.returncode
    stamp = re.search(r"\d{4}-\d\d-\d\d-\d{6}", proc.stdout)[0]
    name = "com.apple.TimeMachine."+stamp+".local"
    uid, = [key for key in after.keys()-before.keys() if after[key]["SnapshotName"] == name]
    point = root/label
    point.mkdir(mode=0o700)
    sp.run(["/sbin/mount_apfs", "-s", name, "-o", "ro,nobrowse", volume, point], check=True, timeout=45)
    assert (point/marker.relative_to("/")).read_text() == label
    fd = os.open(point, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
    if mode != "fd":
        os.close(fd)
        fd = None
    if mode == "released":
        sp.run(["/sbin/umount", point], check=True, timeout=30)
    tracked[uid] = dict(name=name, label=label, point=point, fd=fd, created=time.monotonic())
    observe("ready-"+label)
    time.sleep(2)


# Reverse the second block to expose order effects. Each creation also
# provides a short-interval control. The last request probes the aged group.
for i, mode in enumerate(("released", "mount", "fd", "fd", "mount", "released")):
    create(f"{i}-{mode}", mode)
logs()
deadline = time.monotonic()+60*minutes
while time.monotonic() < deadline:
    time.sleep(max(0, min(300, deadline-time.monotonic())))
    observe("aging")
    logs()
create("aged-trigger", "released")
for delay in (5, 30, 90):
    time.sleep(delay)
    observe("settling")
    logs()
emit("complete", minutes=minutes)
