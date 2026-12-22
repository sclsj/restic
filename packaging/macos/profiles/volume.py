"""Full-volume CLI trials. Only run inside an ephemeral hosted Mac."""
import ctypes
import json
import os
from pathlib import Path
import plistlib
import re
import secrets
import shutil
import signal
import subprocess
import time

from payload import GiB

LIVE, DISK, DIFF, SCAN = "live-daemon", "disk-history", "snapshot-diff", "scan"
FLAGS = {LIVE: ["--use-fsevents"], DISK: ["--use-fsevents"],
         DIFF: ["--apfs-snapshot-diff"], SCAN: [],
         "baseline": ["--use-fsevents", "--apfs-snapshot-diff"]}


def clone(src, dst):
    # No silent fallback to a physical copy if the filesystem changes.
    if clonefile(os.fsencode(src), os.fsencode(dst), 0):
        raise OSError(ctypes.get_errno(), "APFS baseline clone failed")
    return dst


clonefile = ctypes.CDLL(None, use_errno=True).clonefile
clonefile.argtypes = [ctypes.c_char_p, ctypes.c_char_p, ctypes.c_int]
clonefile.restype = ctypes.c_int


class Campaign:
    def __init__(self, runner, out, profile, prior, current, ops, shape, pilot=False):
        self.root = Path.cwd()
        assert self.root.parent == Path("/private/tmp") and self.root.name.startswith("measured-")
        assert os.getenv("RESTIC_EPHEMERAL_MAC") == "1" and os.geteuid() == 0
        assert os.getenv("GITHUB_ACTIONS") == "true" and __debug__
        self.runner, self.out, self.profile = runner, out, profile
        self.pilot = pilot
        self.binary = str(runner/"measured-cli")
        self.env = dict(PATH=os.environ["PATH"], HOME=str(self.root),
                        GOMEMLIMIT="3GiB", RESTIC_PASSWORD=secrets.token_hex(24),
                        RESTIC_REPOSITORY=str(self.root/"repo"), RESTIC_CACHE_DIR=str(self.root/"cache"))
        self.started = time.monotonic()
        self.deadline = self.started + 60*float(os.environ["MEASURED_MINUTES"])
        self.daemons = {}
        self.prior, self.current = prior, current
        self.rows = []
        self.report = dict(profile=profile, prior=prior, current=current, operations=ops,
                           shape=shape, samples=self.rows, verified=[], daemons=[], pending=[])
        self.expected = None
        self.minimum = self.start_free = shutil.disk_usage(".").free
        self.budget = min(58*GiB, self.start_free-38*GiB)
        if self.budget < 30*GiB:
            raise RuntimeError("insufficient free disk for measured source plus safety reserve")
        self.stage = "generate"
        self.disk("before-source")

    def disk(self, label):
        data = subprocess.check_output(["/usr/sbin/diskutil", "apfs", "listSnapshots",
                                        "-plist", "/System/Volumes/Data"])
        count = len(plistlib.loads(data)["Snapshots"])
        free = self.guard()
        row = dict(stage=label, free_bytes=free, snapshots=count,
                   elapsed=round(time.monotonic()-self.started, 2), min_free=self.minimum)
        print("DISK", json.dumps(row), flush=True)
        with (self.out/"disk.jsonl").open("a") as f:
            print(json.dumps(row), file=f)
        return free

    def guard(self):
        free = shutil.disk_usage(".").free
        self.minimum = min(self.minimum, free)
        if free < 9*GiB:
            raise RuntimeError(f"{self.stage} hit 9 GiB free-space guard")
        if time.monotonic() > self.deadline:
            raise RuntimeError(f"{self.stage} exhausted runner time budget")
        return free

    def adapt(self, payload):
        free = self.guard()
        # The long profile needs ~13 GiB just to apply the edits
        # while its original snapshot retains every displaced block.
        # Active candidates and clone templates are created up front.
        reserve = (39 if self.profile=="short" else 52)*GiB
        upfront = (4 if self.profile=="short" else 17)*GiB
        used = self.start_free-free
        fraction = min(1, payload.paths/self.prior)
        target = upfront + max(0, self.start_free-reserve-upfront)*fraction
        excess = used-target
        level = (2 if excess>GiB//2 else 1 if excess>0 else
                 -1 if excess < -2*GiB else 0)
        if level != payload.pressure or payload.next_probe%100000 == 0:
            record = dict(paths=payload.paths, free=free, used=used, estimated=payload.spent,
                          pressure=level, elapsed=round(time.monotonic()-self.started,1),
                          counts=dict(payload.counts))
            print("ALLOCATION",json.dumps(record),flush=True)
            with (self.out/"allocation.jsonl").open("a") as f:
                print(json.dumps(record), file=f)
        payload.pressure = level

    def save(self):
        self.report["min_free"] = self.minimum
        (self.out/"results.json").write_text(json.dumps(self.report, indent=2))

    def cli(self, *args):
        return subprocess.check_output([self.binary, *args], env=self.env, text=True, timeout=180)

    def command(self, label, cmd, env=None):
        self.stage = label
        self.disk("before-"+label)
        path = self.out/(label+".log")
        start = time.monotonic()
        with path.open("w") as f:
            proc = subprocess.Popen(cmd, env=env or self.env, stdout=f, stderr=subprocess.STDOUT,
                                    start_new_session=True)
            try:
                while proc.poll() is None:
                    try:
                        proc.wait(timeout=20)
                    except subprocess.TimeoutExpired:
                        free = self.guard()
                        print("RUNNING", label, round(time.monotonic()-start), "free_GiB", round(free/GiB,2))
            finally:
                if proc.poll() is None:
                    os.killpg(proc.pid, signal.SIGTERM)
                    proc.wait(timeout=30)
        text = path.read_text()
        if proc.returncode:
            print(text[-3200:])
            raise subprocess.CalledProcessError(proc.returncode, cmd)
        self.disk("after-"+label)
        return text

    def start_daemon(self, number):
        path = self.root/f"socket-{number}"
        journal = self.root/f"daemon-{number}.wal"
        with (self.out/f"daemon-{number}.log").open("w") as f:
            proc = subprocess.Popen([self.binary,"fseventsd","--socket",str(path),"--journal",str(journal),
                                     "--watch",str(self.root/"src"),"--latency","100ms"],
                                    env=self.env,stdout=f,stderr=subprocess.STDOUT)
        self.daemons[number] = (proc, journal)
        for _ in range(120):
            if proc.poll() is not None:
                raise RuntimeError("daemon exited during startup")
            if path.exists() and "history_done=true" in self.cli("fseventsd","status","--socket",str(path)):
                return
            time.sleep(.25)
        raise RuntimeError("daemon did not establish history")

    def stop_daemon(self, number):
        proc, journal = self.daemons.pop(number)
        if proc.poll() is not None:
            raise RuntimeError("unexpected daemon exit")
        proc.terminate()
        _, status, usage = os.wait4(proc.pid, 0)
        proc.returncode = os.waitstatus_to_exitcode(status)
        self.report["daemons"].append(dict(trial=number, cpu=usage.ru_utime+usage.ru_stime,
                                           rss_mib=usage.ru_maxrss/2**20, journal_bytes=journal.stat().st_size))
        self.save()

    def backup(self, mode, phase, parent, number=0):
        # The disk reader gets a private socket path with no listener.
        socket = self.root/f"socket-{number if mode==LIVE else 0 if mode=='baseline' else 'absent'}"
        label = f"{number}-{mode}-{phase}"
        time.sleep(2)
        text = self.command(label, ["/usr/bin/time","-l",self.binary,"backup","--use-fs-snapshot",
            "--no-scan","--resume=false","--exclude-tm-excluded=false","--index-cache-size","512",
            "--fsevents-autostart=false","--fsevents-socket",str(socket),*FLAGS[mode],"src"])
        wall, user, system = map(float,re.search(r"([.\d]+) real\s+([.\d]+) user\s+([.\d]+) sys",text).groups())
        rss = int(re.search(r"(\d+)\s+maximum resident set size",text)[1])
        metrics, = re.findall(r"MEASURED_CLI (\{[^\n]+\})",text)
        plans = re.findall(r"(?:fsevents|apfs) \[([^]]+)\]",text)
        selected = plans[-1] if plans else ("scan" if mode==SCAN else "full-read")
        snaps = json.loads(self.cli("snapshots","--json"))
        assert len(snaps) == {"initial":1,"quiet":2,"first":3,"warm":4}[phase]
        snap = max(snaps,key=lambda s:s["time"])
        assert snap.get("parent") == (parent["id"] if parent else None)
        summary = snap["summary"]
        changed = phase in ("first","warm")
        assert summary["total_files_processed"] == (self.current if changed else self.prior), summary
        assert summary["total_bytes_processed"] == self.report["logical_after" if changed else "logical_before"], summary
        if phase in ("warm","quiet"):
            assert parent["tree"] == snap["tree"] and summary["data_blobs"] == 0
        if phase=="first":
            assert snap["tree"] != parent["tree"]
        row = dict(json.loads(metrics), mode=mode, selected=selected, phase=phase, trial=number,
                   wall=wall, cpu=round(user+system,2), cpu_pct=round(100*(user+system)/wall,1),
                   rss_mib=round(rss/2**20,2), id=snap["id"], parent=snap.get("parent"),
                   tree=snap["tree"], files=summary["total_files_processed"],
                   logical=summary["total_bytes_processed"], added=summary["data_added_packed"])
        assert row["opens"] and row["puts"]
        if phase=="initial":
            assert row["reads"]==self.prior and row["source_bytes"]>0
        self.rows.append(row)
        self.save()
        print("MEASURE",json.dumps(row),flush=True)
        return row

    def verify(self, label, row):
        # A content-addressed root already matched to every source entry
        # can be reused as an oracle. Check all packs in EACH working copy.
        if self.expected is None:
            text = self.command(label+"-source",[str(self.runner/"measured.test"),"-test.v",
                "-test.run","^TestMeasuredPublished$","-test.timeout","110m"],
                dict(self.env, RESTIC_EPHEMERAL_MAC="1", MEASURED_SNAPSHOT=row["id"],
                     RESTIC_TEST_PASSWORD=self.env["RESTIC_PASSWORD"]))
            assert f"MEASURED_PUBLISHED id={row['id']} tree={row['tree']}" in text
            source = re.search(r"MEASURED_VERIFY (.+)",text)[1].split()
            stats = {k:float(v) if k=="seconds" else int(v) for k,v in (s.split("=") for s in source)}
            assert stats["files"]==self.current and stats["logical"]==row["logical"]
            if not self.pilot:
                assert stats["dirs"] == (1315257 if self.profile=="short" else 1361006)
                assert stats["symlinks"] == (312804 if self.profile=="short" else 336828)
                assert stats["hardlink_paths"] == (372217 if self.profile=="short" else 371866)
            print("SOURCE",json.dumps(stats))
            self.report["source"] = stats
            self.expected = row["tree"]
        assert self.expected == row["tree"], "incremental trees disagree"
        self.command(label+"-packs",[self.binary,"check","--read-data"])
        self.report["verified"].append(label)
        self.save()

    def trial(self, number, mode, baseline):
        label = f"{number}-{mode}"
        before = self.disk("before-fork-"+label)
        if before < 16*GiB:
            raise RuntimeError("insufficient reserve for a new working repository")
        for path in ("repo","cache"):
            shutil.copytree(path+"-base",path,copy_function=clone)
        try:
            first = self.backup(mode,"first",baseline,number)
            warm = self.backup(mode,"warm",first,number)
            self.verify(label,first)
            assert first["tree"] == warm["tree"] == self.expected
            if mode==LIVE:
                self.stop_daemon(number)
        finally:
            for path in ("repo","cache"):
                shutil.rmtree(path)
            os.sync()
            after = self.disk("cleaned-"+label)
            self.report.setdefault("cleanup",{})[label] = dict(before=before,after=after,delta=before-after)
            self.save()

    def compare(self, forest, initial, mutate, validate):
        after_seed = self.disk("after-source")
        self.report.update(background=forest, seed_delta=self.start_free-after_seed,
                           logical_before=sum(initial["logical_before"].values()))
        print("GENERATED", json.dumps(initial),flush=True)
        assert after_seed >= (27 if self.profile=="short" else 39)*GiB
        self.save()
        # Each live pass needs a distinct daemon which has observed the
        # entire window. One pass may acknowledge and prune its own WAL.
        schedule = os.getenv("MEASURED_TRIALS", "main")
        if schedule=="main":
            order = [LIVE, DISK, SCAN] if self.profile=="short" else [DISK, LIVE, SCAN]
            trials = [(n,m) for n,modes in [(1,order),(2,order[1:]+order[:1])] for m in modes]
            trials.extend([(1,DIFF),(2,DIFF)])
        else:
            trials = [(int(t[0]),t[2:]) for t in schedule.split(",")]
            assert all(n in (1,2) and m in FLAGS and m!="baseline" for n,m in trials)
        self.cli("init")
        try:
            for n in [0]+[n for n,m in trials if m==LIVE]:
                self.start_daemon(n)
            full = self.backup("baseline","initial",None)
            baseline = self.backup("baseline","quiet",full)
            assert baseline["selected"]==LIVE, baseline
            assert list(Path("cache").glob("restic-fsevents-cursor-*"))
            assert list(Path("cache").glob("restic-apfs-diff-*"))
            self.stop_daemon(0)
            for name in ("repo","cache"):
                os.rename(name,name+"-base")
            self.stage = "mutate"
            before = self.disk("before-edits")
            mutate()
            stats = validate()
            self.report.update(payload=stats, logical_after=sum(stats["logical_after"].values()),
                               mutation_delta=before-self.disk("after-edits"))
            print("MUTATED",json.dumps(stats),flush=True)
            self.save()
            estimates = {LIVE:2000, DISK:2600, SCAN:3000, DIFF:12200}
            pending = []
            for n, mode in trials:
                remaining = self.deadline-time.monotonic()
                if schedule=="main" and self.expected and (
                        remaining < estimates[mode]*1.13+300 or self.guard() < 16*GiB):
                    pending.append(f"{n}-{mode}")
                    continue
                start = time.monotonic()
                checking = self.expected is None
                self.trial(n,mode,baseline)
                verification = self.report["source"]["seconds"] if checking else 0
                estimates[mode] = time.monotonic()-start-verification
            self.report["pending"] = pending
            self.finish(schedule)
        finally:
            for number in list(self.daemons):
                self.stop_daemon(number)

    def finish(self,schedule):
        self.save()
        wrong = [r["mode"] for r in self.rows if r["mode"]!="baseline" and r["mode"]!=r["selected"]]
        lines = [f"## {self.profile} · {schedule}", "",
            f"{self.current:,} files. Verified {len(self.report['verified'])} strategy pairs. "
            f"Minimum free {self.minimum/GiB:.2f} GiB. Remaining trials {self.report['pending']}.",
            "", "| Trial | Request | Phase | Selected | Wall s | CPU s | CPU % | RSS MiB | Opens | Starts | Read MiB | Sent MiB | Received MiB |",
            "|---|---|---|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|"]
        for r in self.rows:
            lines.append(f"| {r['trial']} | {r['mode']} | {r['phase']} | {r['selected']} | {r['wall']} | "
                         f"{r['cpu']} | {r['cpu_pct']} | {r['rss_mib']} | {r['opens']} | {r['reads']} | "
                         f"{r['source_bytes']/2**20:.2f} | {r['sent']/2**20:.2f} | {r['received']/2**20:.2f} |")
        (self.out/"summary.md").write_text("\n".join(lines)+"\n")
        assert self.expected and not wrong, f"fallback is not a valid timing for {wrong}"
        print("MATCHED",self.profile,self.expected,self.report["verified"])
