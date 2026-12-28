"""Run only as the suffix of the guarded, pinned hosted snapshot probe."""
import mmap
import random
import threading
from concurrent.futures import ThreadPoolExecutor

assert os.environ["GITHUB_REPOSITORY"] == "sclsj/restic"
assert os.environ["GITHUB_REF"] == "refs/heads/test/apfs-producer-soak-20261228"
seed = int(os.environ["SOAK_SEED"])
assert 0 <= seed < 10
evidence = Path(os.environ["RUNNER_TEMP"]) / "evidence" / "events.jsonl"
length = 128 * 1024
edges = (0, 1, 4095, 4096, 4097, 16383, 16384, 16385, 65535, 65536, length - 1)
names = [f"{kind}-{number}" for kind in ("data", "fork", "sparse") for number in range(16)]
regions = {}
views = {}
shots = {}
states = {}
issues = collections.Counter()


def event(kind, **fields):
    row = dict(event=kind, seed=seed, build=build.decode(), sha=os.environ["GITHUB_SHA"], **fields)
    line = json.dumps(row, sort_keys=True)
    print(line, flush=True)
    with evidence.open("a") as output:
        print(line, file=output)


def measure(label, operation):
    return operation()


def stream_path(path):
    return Path(str(path) + "/..namedfork/rsrc") if path.name.startswith("fork-") else path


def create():
    rng = random.Random(seed)
    root = source / "src"
    root.mkdir()
    outside = source / "outside"
    outside.mkdir()
    for kind in ("data", "fork", "sparse"):
        template = outside / (kind + "-base")
        template.write_bytes(b"owner")
        stream_path(template).write_bytes(rng.randbytes(length))
    for number, name in enumerate(names):
        path = root / name
        template = outside / (name.split("-")[0] + "-base")
        assert lib.clonefile(os.fsencode(template), os.fsencode(path), 0) == 0, c.get_errno()
        alias = outside / name
        os.link(path, alias)
        with stream_path(alias).open("r+b", buffering=0) as handle:
            assert os.pwrite(handle.fileno(), bytes([number]), 80 + number) == 1
            if not name.startswith("sparse-"):
                region = mmap.mmap(handle.fileno(), 0, access=mmap.ACCESS_WRITE, trackfd=False)
                region[17001] ^= 1
                region.flush()
                regions[name] = region
        if number % 2 == 0:
            alias.unlink()


def mutate(epoch, tick):
    rng = random.Random((seed << 40) + (epoch << 32) + tick)
    for number, (name, region) in enumerate(regions.items()):
        if tick and rng.randrange(4):
            continue
        position = rng.choice((17001, rng.choice(edges), rng.randrange(length)))
        region[position] ^= rng.randrange(1, 256)
        if number % 4 == epoch % 4:
            region.flush()
    number = (seed + tick) % 16
    path = source / ("outside" if number % 2 else "src") / f"sparse-{number}"
    with path.open("r+b", buffering=0) as handle:
        offset = rng.randrange(length // 4096) * 4096
        if tick % 3 == 0:
            fcntl.fcntl(handle, int(os.environ["PUNCH_CMD"]), struct.pack("=IIqq", 0, 0, offset, 4096))
        elif tick % 3 == 1:
            handle.truncate(rng.choice(edges))
            handle.truncate(length)
        assert os.pwrite(handle.fileno(), rng.randbytes(32), offset + 31) == 32


def freeze(label):
    shots[label] = snapshot()
    mount = pin(source, shots[label], "view-" + label)
    frozen = {}
    for name in names:
        path = mount / "src" / name
        info_row = path.stat()
        content = stream_path(path).read_bytes()
        assert len(content) == length
        frozen[name] = (info_row.st_ino, (info_row.st_size, info_row.st_mtime_ns, info_row.st_ctime_ns), content)
    run("/sbin/umount", mount)
    views[label] = frozen
    event("freeze", endpoint=label, xid=shots[label]["SnapshotXID"], uuid=shots[label]["SnapshotUUID"])


def decode(pair, trial):
    decoder = Decoder(save=True)
    def feed(chunk):
        stride = (len(chunk), 4093, 65537, 16383)[trial % 4]
        for offset in range(0, len(chunk), stride):
            decoder.feed(chunk[offset:offset + stride])
    stream(shots[pair[0]], shots[pair[1]], feed)
    assert decoder.done and not decoder.tail and not decoder.flags, sorted(decoder.flags)
    return decoder


def advance(prior, decoder):
    ordinary, forks = prior
    return ordinary | decoder.owner_stream, {key: value for key, value in forks.items() if key not in decoder.drop_forks} | decoder.forks


def replay(before, sid, decoder):
    result = bytearray(before)
    for opcode, offset, size in decoder.ranges.get(sid, ()):
        if offset >= len(result):
            continue
        count = min(size, len(result) - offset)
        assert opcode in (9, 10, 12)
        result[offset:offset + count] = decoder.payload[sid, offset][:count] if opcode == 9 else bytes(count)
    return result


def verify(pair, trial):
    left, right = pair
    decoder = decode(pair, trial)
    current = advance(states[left], decoder)
    native_ids = native(shots[left], shots[right]) if trial == 0 else None
    counts = collections.Counter()
    for name in names:
        old_id, old_stat, before = views[left][name]
        owner, new_stat, after = views[right][name]
        assert owner == old_id
        kind = name.split("-")[0]
        forked = kind == "fork"
        sid = current[forked].get(owner, None if forked else owner)
        changed = before != after
        if changed:
            counts[kind] += 1
            if old_stat == new_stat and native_ids is not None and owner not in native_ids:
                counts["native_silent_" + kind] += 1
        problem = None
        if not sid:
            problem = "unresolved"
        elif changed and owner not in decoder.ids and sid not in decoder.ids and sid not in decoder.ranges:
            problem = "no_signal"
        elif replay(before, sid, decoder) != after:
            problem = "replay_mismatch"
        elif right in states and states[right][forked].get(owner, None if forked else owner) != sid:
            problem = "mapping_disagreement"
        if problem:
            issues[problem] += 1
            counts[problem] += 1
            if issues[problem] <= 12:
                event("question", pair=pair, trial=trial, name=name, reason=problem, owner=owner, sid=sid,
                      old_sid=states[left][forked].get(owner), owner_record=owner in decoder.ids,
                      ranges=decoder.ranges.get(sid, [])[:40], changed=changed,
                      before=hashlib.sha256(before).hexdigest(), after=hashlib.sha256(after).hexdigest())
    states.setdefault(right, current)
    event("comparison", pair=pair, trial=trial, counts=dict(counts), wire_bytes=decoder.n, streams=len(decoder.ranges))
    assert counts["data"] and counts["fork"] and counts["sparse"], counts


def exercise(epoch, pairs):
    stop = threading.Event()
    def writer():
        tick = 0
        while not stop.is_set():
            mutate(epoch, tick)
            tick += 1
            stop.wait(0.25)
        return tick
    start = time.monotonic()
    trial = 0
    with ThreadPoolExecutor(max_workers=1) as pool:
        worker = pool.submit(writer)
        try:
            while time.monotonic() - start < 930:
                trial += 1
                verify(pairs[(trial - 1) % len(pairs)], trial)
                if worker.done():
                    worker.result()
                stop.wait(min(12, max(0, start + 930 - time.monotonic())))
        finally:
            stop.set()
            ticks = worker.result()
    event("window", epoch=epoch, seconds=time.monotonic() - start, trials=trial, ticks=ticks)


event("start")
shots["Z"] = snapshot()
create()
freeze("A")
states["A"] = advance(({}, {}), decode("ZA", 0))
mutate(1, 0)
freeze("B")
verify("AB", 0)
exercise(2, ["AB"])
freeze("C")
for pair in ("BC", "AC"):
    verify(pair, 0)
exercise(3, ["BC", "AC", "AB"])
freeze("D")
for pair in ("CD", "BD", "AD"):
    verify(pair, 0)
for region in regions.values():
    region.close()
for label, frozen in views.items():
    mount = pin(source, shots[label], "recheck-" + label)
    for name, (owner, stamp, content) in frozen.items():
        path = mount / "src" / name
        assert path.stat().st_ino == owner and stream_path(path).read_bytes() == content
    run("/sbin/umount", mount)
event("complete", questions=dict(issues))
assert not issues, issues
