# Executed under native_matrix.py only after UUID-bound isolated mount checks.
import sys
profile=os.environ["PROFILE_CASE"]
assert profile in ("pilot","short","long")
variant="short" if profile=="pilot" else profile
directory=Path(sys.argv[0]).resolve().parent
assert directory.name=="profiles"
os.environ["MEASURED_SCALE"]="volume"
sys.argv[1]=variant
program=(directory/"run.py").read_text().split('    forest = seed(job.guard)')[0]
assert program.count("os.chdir(tempfile.mkdtemp(")==1
program="\n".join(l for l in program.splitlines() if not l.startswith("os.chdir(tempfile.mkdtemp("))
env={"__file__":str(directory/"run.py")}
exec(program,env)
assert Path.cwd().parent==volume and os.stat(".").st_dev==volume.stat().st_dev
job=env["job"]
if profile=="pilot":
    root=Path("src")
    root.mkdir()
    for i in range(100):
        folder=root/f"q{i}"
        folder.mkdir()
        for j in range(100):
            (folder/f"f{j:04d}").write_bytes(bytes((i,j)))
    os.link(root/"q0/f0000",root/"q1/pair")
    os.link(root/"q0/f0001",root/"q1/another")
    os.symlink("../q0/f0000",root/"q1/symlink")
    initial,total=10002,10003
else:
    initial,total=env["prior_count"],env["total"]
    stats=env["seed"](job.guard)
    env["payload"].adapt=None
    print("FOREST",stats,flush=True)
job.disk("seeded")
os.environ["PROFILE_BEFORE"]=str(initial)
os.environ["PROFILE_AFTER"]=str(total)
prev=snapshot()
