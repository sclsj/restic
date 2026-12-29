if profile=="pilot":
    (root/"q0/f0000").write_bytes(b"rewrite")
    (root/"q9/new").write_bytes(b"new")
    (root/"q9/f0000").write_bytes(b"other")
    samples=["q0/f0000","q0/f0001","q1/pair","q1/another","q9/new","q9/f0000","q98/f0099"]
else:
    env["mutate"](check=job.guard)
    print("VALIDATED_GENERATOR",env["validate"](),flush=True)
job.disk("mutated")
point=snapshot()
def witnesses():
    # Called when the selector has already returned its unpublished tree.
    if profile=="pilot":return samples
    frozen=pins[point["SnapshotUUID"]][1]/Path("src").absolute().relative_to(volume)
    names=[]
    wide=env["wide"][0]
    for i in range(0,256,2):
        pair=[f"{wide}/keep-{j:06d}"[4:] for j in (i,i+1)]
        if (frozen/pair[0]).stat().st_size<=2<<20 and (frozen/pair[0]).samefile(frozen/pair[1]):names+=pair
        if len(names)==8:break
    assert len(names)>=4
    per={}
    for path,shape in env["tree"]:
        if shape.slot==0:continue
        for op,i,name in env["names"](path,shape):
            if op=="removed" or per.get(op,0)>=2:continue
            if (frozen/name[4:]).stat().st_size<=2<<20:
                names.append(name[4:])
                per[op]=per.get(op,0)+1
        if len(per)>=5 and min(per.values())>=2:break
    assert len(per)>=4
    print("SAMPLE_CATEGORIES",per,flush=True)
    return names
deliver("B",point)
pending_retire=prev
prev=point
job.disk("complete")
