"""Replay anonymous directory histograms on disposable APFS storage only."""
from collections import namedtuple
import hashlib
import json
import os
from pathlib import Path
import random
import re
import shutil
import subprocess
import sys
import tempfile
import time

if sys.platform != "darwin" or os.getenv("GITHUB_ACTIONS") != "true" or not __debug__:
    raise SystemExit("requires hosted macOS CI with Python assertions enabled")

variant = sys.argv[1]
assert variant in ("short", "short-single", "long")
short = variant != "long"
linked = variant != "short-single"
histogram = Path(__file__).resolve().with_name("short.tsv" if short else "long.tsv")
runner = Path(os.environ["RUNNER_TEMP"]).resolve()
out = runner / "profiles" / variant
out.mkdir(parents=True, exist_ok=True)
scale = os.getenv("MEASURED_SCALE", "control")
assert scale in ("control", "plan", "volume")
large = scale != "control"
if large:
    assert linked
    from background import background
    from payload import GiB, Payload
    if scale == "volume":
        assert os.geteuid() == 0 and os.getenv("RESTIC_EPHEMERAL_MAC") == "1"
    else:
        assert os.geteuid() != 0
os.chdir(tempfile.mkdtemp(dir="/private/tmp" if large or os.getenv("NATIVE_RUN")=="1" else runner, prefix="measured-"))
if shutil.disk_usage(".").free < 10 << 30:
    raise SystemExit("insufficient runner space")

# These are exact totals over the active part of the newer tree. Each
# untouched subtree is represented by a directory with a single small file.
def reconstruct():
    rng = random.Random(571)
    with histogram.open() as source:
        Shape = namedtuple("Shape", next(source).split())
        groups = [Shape(*map(int, line.split())) for line in source]
    slots = {}
    result = []
    for shape in groups:
        for _ in range(shape.count):
            if shape.depth == 0:
                assert not result
                path = "src"
            else:
                choices = slots[shape.depth, shape.slot]
                i = rng.randrange(len(choices))
                choices[i], choices[-1] = choices[-1], choices[i]
                path = choices.pop() + f"/d{len(result):07d}"
            result.append((path, shape))
            for slot, count in enumerate(shape[3:8]):
                if count:
                    slots.setdefault((shape.depth+1, slot), []).extend([path]*count)
    assert not any(slots.values())
    return result

def changed(s):
    return s.added+s.replaced+s.grew+s.shrank+s.same+s.ctime

tree = reconstruct()
wide, = [(p,s) for p,s in tree if s.files > 140000]
assert (wide[1].depth, wide[1].files, changed(wide[1]), wide[1].linked) == (
    (9,146113,4,49252) if short else (9,151264,6869,47686))
parents = [(p,s) for p,s in tree if changed(s)]
shape = dict(parents=len(parents), grandparents=len({os.path.dirname(p) for p,s in parents}),
             siblings=sum(s.files-changed(s) for p,s in parents),
             all_changed=sum(s.files for p,s in parents if changed(s)==s.files),
             in_new=sum(s.files for p,s in parents if s.slot==2),
             new_dirs=sum(s.slot in (1,2) for _,s in tree),
             gone_dirs=sum(s.slot==0 for _,s in tree),
             reached=sum(s.files for _,s in tree), linked=sum(s.linked for _,s in tree),
             quiet=sum(s.quiet for _,s in tree))
assert tuple(shape.values()) == ((142,76,176647,95,34,14,4,177316,49255,26868) if short else
                                 (84669,23656,343996,305845,207559,56639,1825,697003,50126,48119)), shape
ops = {key:sum(getattr(s,key) for _,s in tree) for key in
       ("added","removed","replaced","grew","shrank","same","ctime")}
assert tuple(ops.values()) == ((52,2,56,60,3,82,1) if short else
                               (232340,27517,52281,821,127,4933,50958)), ops
candidates = sum(changed(s) for _,s in tree)
total = shape["reached"] + shape["quiet"]
if large:
    total = 9065282 if short else 9268755
prior_count = total - ops["added"] + ops["removed"]
print("PROFILE", variant, shape, ops, "current", total, "prior", prior_count, flush=True)

def data(path, version="old"):
    return hashlib.sha256((version+path).encode()).digest()

def write(path, payload):
    with open(path, "xb") as f:
        f.write(payload)

def names(path, s):
    for op in ops:
        for i in range(getattr(s, op)):
            yield op, i, f"{path}/{op}-{i:06d}"

def create(path, op, links=1):
    if large:
        payload.create(path, op, links)
    else:
        write(path, data(path, "added" if op=="added" else "old"))

def aliases(paths, op="unchanged"):
    # Match link names without inferring any original inode relationships.
    # Use pairs plus a final triple for odd counts. The single-link control
    # has exactly the same file bytes at every path.
    i = 0
    while i < len(paths):
        n = 3 if len(paths)-i == 3 else 2
        assert i+n <= len(paths)
        ref = paths[i]
        if large:
            create(ref, op, n)
        else:
            write(ref, data(ref))
        for other in paths[i+1:i+n]:
            if linked:
                os.link(ref, other)
            else:
                write(other, data(ref))
        i += n

def other_entries(path, s):
    for i in range(s.other):
        os.symlink("synthetic-target", f"{path}/sym{i}")

def seed(check=None):
    roots, inherited = [], {}
    exposed = 0
    unchanged_links, wide_links, edited_links = [], [], []
    for path, s in tree:
        if s.slot in (1,2):
            continue
        broad = inherited.get(os.path.dirname(path), False) or bool(changed(s) or s.removed)
        inherited[path] = broad
        exposed += s.files if broad else changed(s)+s.linked
        os.mkdir(path)
        other_entries(path, s)
        for i in range(s.quiet):
            directory = f"{path}/q{i}"
            os.mkdir(directory)
            if large:
                roots.append((directory, broad))
            else:
                write(directory+"/cold", data(directory))
        for i in range(s.files-changed(s)):
            p = f"{path}/keep-{i:06d}"
            if i < s.linked:
                (wide_links if path==wide[0] else unchanged_links).append(p)
            else:
                create(p, "unchanged")
        for op,i,p in names(path,s):
            if short and path==wide[0] and op=="same":
                edited_links.append(p)
            elif op!="added":
                create(p, op)
    aliases(unchanged_links)
    aliases(wide_links)
    aliases(edited_links, "same")
    if large:
        exposed += sum(s.files for _,s in tree if s.slot in (1,2))
        return background(short, roots, lambda p, links=1: create(p,"unchanged",links),
                          check, sum(s.files>0 for _,s in tree),
                          (4079835 if short else 6516356)-exposed)

def mutate(only_wide=False, check=None):
    edits = 0
    gone, added_links = [], []
    for path,s in tree:
        if short and not large and (path==wide[0]) != only_wide:
            continue
        if s.slot in (1,2):
            os.mkdir(path)
            other_entries(path,s)
        if s.slot==0:
            gone.append(path)
        for op,i,p in names(path,s):
            if large:
                edits += 1
                if edits % 250 == 0 and scale == "volume":
                    time.sleep(.15)
                if edits % 25000 == 0:
                    check()
            if op=="removed":
                os.unlink(p)
            elif op=="added":
                if path==wide[0] and i<2986:
                    added_links.append(p)
                else:
                    create(p, "added")
            elif large:
                if not (short and path==wide[0] and op=="same" and i%2):
                    payload.edit(p,op)
            elif op=="replaced":
                write(p+".tmp", data(p,"replace"))
                os.replace(p+".tmp", p)
            elif op=="grew":
                with open(p,"ab") as f:
                    f.write(data(p,"grow"))
            elif op=="shrank":
                os.truncate(p,7)
            elif op=="same":
                # On the short interval the four changes share pairs of
                # inodes. Keep the single-link control byte-identical.
                key = f"{path}/same-{i//2*2:06d}" if short and path==wide[0] else p
                with open(p,"r+b") as f:
                    f.write(data(key,"same"))
                os.utime(p, (1600000000,1600000000))
            elif op=="ctime":
                if i%2:
                    os.chmod(p,0o640)
                else:
                    before = os.stat(p)
                    with open(p,"r+b") as f:
                        f.write(data(p,"hidden"))
                    os.utime(p,ns=(before.st_atime_ns,before.st_mtime_ns))
    for path in reversed(gone):
        os.rmdir(path)
    aliases(added_links, "added")

def validate():
    stats = payload.stats()
    assert stats["pending_edits"] == 0, stats
    assert sum(stats["logical_after"][k] for k in ops if k!="removed") == (
        2065558496 if short else 68860177025), stats
    assert sum(payload.aliases.values())+sum(payload.singles.values())==total+ops["removed"]
    assert payload.aliases == ({"unchanged":372213, "same":4} if short else
                               {"unchanged":368880, "added":2986})
    for key, count in ops.items():
        assert payload.singles[key]+payload.aliases[key] == count
    return stats

if scale == "plan":
    # Dry traversal on Actions catches invalid histogram arithmetic and
    # path counts before using the privileged runner or writing payloads.
    from unittest.mock import patch
    from contextlib import ExitStack
    payload = Payload(short, 48*GiB)
    def no_io(*args, **kwargs):
        pass
    payload._new = no_io
    payload.edit = lambda path, op: payload.pending.pop(path, None)
    with ExitStack() as stack:
        for op in ("mkdir","symlink","link","unlink","rmdir"):
            stack.enter_context(patch.object(os, op, no_io))
        forest = seed(no_io)
        mutate(check=no_io)
    print("PLAN", variant, forest, validate())
    sys.exit(0)

if scale == "volume":
    from volume import Campaign
    job = Campaign(runner, out, variant, prior_count, total, ops, shape)
    payload = Payload(short, job.budget)
    payload.adapt = job.adapt
    forest = seed(job.guard)
    payload.adapt = None
    if os.getenv("NATIVE_RUN")=="1":
        from native_matrix import full
        full(variant,lambda:mutate(check=job.guard),validate)
        sys.exit(0)
    job.compare(forest, payload.stats(), lambda: mutate(check=job.guard), validate)
    sys.exit(0)

if os.getenv("NATIVE_RUN")=="1":
    from native_matrix import measured
    measured(variant,seed,mutate,short)
    sys.exit(0)

def event_files(omit_wide):
    # Shallow directory marks cover metadata, nonregular entries and
    # ancestors. Only broaden direct file-delta parents in the coarse case.
    with open("precise.txt","w") as exact, open("coarse.txt","w") as broad:
        for path,s in tree:
            if omit_wide and path==wide[0]:
                continue
            print(0,path,sep="\t",file=exact)
            print(int(bool(changed(s) or s.removed)),path,sep="\t",file=broad)
            for _,_,p in names(path,s):
                print(0,p,sep="\t",file=exact)

samples = []
def run(mode, phase, parent="", files=total):
    env = dict(os.environ, RESTIC_MEASURED_MODE=mode, RESTIC_MEASURED_PHASE=phase,
               RESTIC_MEASURED_PARENT=parent)
    cmd = ["/usr/bin/time","-l",str(runner/"measured.test"),
           "-test.run","^TestAPFSMeasuredProfile$","-test.timeout","30m","-test.v"]
    log = out / f"{phase}-{mode}.log"
    print("START", variant, phase, mode, flush=True)
    with log.open("w") as f:
        proc = subprocess.run(cmd,env=env,stdout=f,stderr=subprocess.STDOUT)
    text = log.read_text()
    if proc.returncode:
        print(text[-4000:])
        proc.check_returncode()
    if mode=="check":
        assert "MEASURED_CHECK tree=" in text
        return
    match = re.search(r"MEASURED_ROOT id=([a-f0-9]{64}) tree=([a-f0-9]{64}) files=(\d+)",text)
    assert match, text[-2000:]
    snap, tree_id, count = match.groups()
    assert int(count)==files,(phase,mode,count,files)
    fields = re.search(r"WORKLOAD mode=\S+ phase=\S+ (.+)",text)[1].split()
    row = {k:float(v) for k,v in (field.split("=",1) for field in fields)}
    row.update(phase=phase, mode=mode, tree=tree_id, id=snap, parent=parent, files=files,
               rss_mib=round(int(re.search(r"(\d+)\s+maximum resident set size",text)[1])/2**20,1))
    index = re.search(r"MEASURED_INDEX events=(\d+) build_ms=([.\d]+)",text)
    if index:
        row.update(events=int(index[1]),index_ms=float(index[2]))
    if mode in ("forced","seed"):
        assert row["reads"]==files,row
    if phase=="first":
        if mode in ("summaries","precise"):
            assert row["reads"]==candidates+(shape["linked"] if linked else 0),row
            assert row["opens"]==(204876 if short else 890840),row
        if mode=="walk":
            assert row["reads"]==candidates,row
    samples.append(row)
    print("MEASURE",variant,json.dumps(row),flush=True)
    (out/"results.json").write_text(json.dumps(dict(variant=variant,shape=shape,operations=ops,samples=samples),indent=2))
    return row

def fork():
    subprocess.run(["/bin/cp","-cR","baseline","state"],check=True)

def trial(mode,phase):
    fork()
    row=run(mode,phase,baseline["id"])
    if mode!="forced":
        run("check",phase+"-"+mode,row["id"])
    shutil.rmtree("state")
    return row

start=time.monotonic()
seed()
print("GENERATED",variant,"seconds",round(time.monotonic()-start,2),flush=True)
os.mkdir("state")
initial=run("seed","initial",files=prior_count)
baseline=run("summaries","quiet",initial["id"],prior_count)
os.rename("state","baseline")
mutate(False)
if short:
    # Same quiescent parent. Apply all other edits, then only the four
    # remaining edits. The first trial never writes to the baseline.
    event_files(True)
    no_wide=trial("summaries","without-wide")
    assert no_wide["tree"]==trial("forced","without-wide")["tree"]
    mutate(True)
event_files(False)
modes=["walk","precise","summaries","coarse"]
if not short:
    modes=modes[2:]+modes[:2]
first={}
for mode in modes:
    fork()
    first[mode]=run(mode,"first",baseline["id"])
    os.rename("state",mode)
# Independent forced reread also measures the work on a rejected window.
# No event collection or simulated wait is charged to the archive timer.
forced=trial("forced","first")
assert len({r["tree"] for r in first.values()}|{forced["tree"]})==1,first
for mode in reversed(modes):
    os.rename(mode,"state")
    warm=run(mode,"warm",first[mode]["id"])
    assert warm["tree"]==forced["tree"]
    run("check",mode,warm["id"])
    shutil.rmtree("state")
print("MATCHED",variant,"files",total,"changes",candidates,"tree",forced["tree"],flush=True)
lines=[f"## Measured {variant} profile","",
       "The fixture retains the active tree and one file per quiet subtree. "
       "Archive times exclude event preparation and verification. "
       "RSS includes process setup and, on forced reads, independent verification.",
       "","| Phase | Mode | Wall s | CPU s | RSS MiB | Opens | Starts | Reference hits / misses | Sent MiB | Received MiB |",
       "|---|---|---:|---:|---:|---:|---:|---:|---:|---:|"]
for r in samples:
    lines.append(f"| {r['phase']} | {r['mode']} | {r['ms']/1000:.2f} | {r['cpu_ms']/1000:.2f} | {r['rss_mib']} | "
                 f"{r['opens']:.0f} | {r['reads']:.0f} | {r['ref_hits']:.0f} / {r['ref_misses']:.0f} | "
                 f"{r['sent']/2**20:.3f} | {r['received']/2**20:.3f} |")
summary="\n".join(lines)+"\n"
(out/"summary.md").write_text(summary)
with open(os.environ["GITHUB_STEP_SUMMARY"],"a") as f:
    f.write(summary)
