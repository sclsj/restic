# Namespace swaps have identical child paths but different file identities. A directory moved into the selection can even have a complete old twin.
def twins(parent, kind):
    for i in range(16):
        directory = parent / f"{kind}-{i:02}"
        (directory / "nest").mkdir(parents=True)
        (directory / "nest" / "name").write_bytes((kind.encode() + bytes([i])) * 1024)
        os.link(directory / "nest" / "name", directory / "alias")


for side in ("north", "south"):
    twins(root, side)
twins(source, "incoming")
twins(root, "outgoing")
for slot in ("red", "blue"):
    d = root / slot
    d.mkdir()
    for i in range(24):
        (d / str(i)).write_bytes(slot.encode() + bytes([i]))
        os.link(d / str(i), d / f"peer-{i}")


def shuffle(step):
    for i in range(16):
        north = root / f"north-{i:02}"
        south = root / f"south-{i:02}"
        tmp = source / "between"
        if i % 2 == 0:
            assert lib.renamex_np(os.fsencode(north), os.fsencode(south), 2) == 0, c.get_errno()
        else:
            north.rename(tmp)
            south.rename(north)
            tmp.rename(south)
        outgoing = root / f"outgoing-{i:02}"
        incoming = source / f"incoming-{i:02}"
        outgoing.rename(tmp)
        incoming.rename(outgoing)
        tmp.rename(incoming)
    for i in range(24):
        x = root / "red" / str(i)
        y = root / "blue" / str(i)
        if i % 2 == 0:
            assert lib.renamex_np(os.fsencode(x), os.fsencode(y), 2) == 0, c.get_errno()
        else:
            x.rename(tmp)
            y.rename(x)
            tmp.rename(y)
    print(f"SHAPE step={step} swapped_directories=16 replaced_directories=16 swapped_aliases=24", flush=True)
