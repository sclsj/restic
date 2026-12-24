"""Apply test instrumentation only in a disposable checkout of the pinned matrix."""
import os
from pathlib import Path
import sys

if sys.platform != "darwin" or os.getenv("RUNNER_ENVIRONMENT") != "github-hosted":
    sys.exit("Hosted Mac only")


def replace(file, before, after):
    p = Path(file)
    s = p.read_text()
    assert s.count(before) == 1, before
    p.write_text(s.replace(before, after))


# Preserve the actual page kinds only for this test. No change to the data used by restic.
apfs = "internal/apfs/native_diff.go"
replace(apfs, "type NativeChanges struct {", """type NativeChanges struct {
    LabRows [][2]uint64""")
replace(apfs, "block[i] = r.id", """block[i] = r.id
            result.LabRows = append(result.LabRows, [2]uint64{r.id, uint64(r.kind)})""")
matrix = "internal/archiver/strategy_matrix_darwin_test.go"
replace(matrix, 'case "walk", "clone":', '''case "shadow":
                // Observe which directories a positive-only plan would reach.
                // No returned path list can authorize reuse, even on a clean run.
                fallback = true
                o.ForceReadFiles = true
                if native != nil {
                    start := time.Now()
                    payload, e := json.Marshal(native.LabRows)
                    workloadOK(t, e)
                    cmd := exec.CommandContext(ctx, os.Getenv("MATRIX_PYTHON"), filepath.Join(os.Getenv("MATRIX_LAB"), "shadow.py"), a.MountPoint, b.MountPoint, src)
                    cmd.Stdin = strings.NewReader(string(payload))
                    cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
                    workloadOK(t, cmd.Run())
                    fmt.Printf("LAB subprocess_including_oracle_ms=%.3f\\n", float64(time.Since(start))/1e6)
                }
            case "walk", "clone":''')
replace(matrix, 'if !equal && (mode == "native"', 'if !equal && (mode == "shadow" || mode == "native"')
work = "internal/archiver/apfs_workload_darwin_test.go"
replace(work, 't.Logf("WORKLOAD mode=', '''var ru syscall.Rusage
    workloadOK(t, syscall.Getrusage(syscall.RUSAGE_SELF, &ru))
    t.Logf("HIGHWATER mode=%s process_rss_bytes=%d", mode, ru.Maxrss)
    t.Logf("WORKLOAD mode=''')
fixture = "packaging/macos/profiles/mutations.py"
replace(fixture, "    a=snapshot()", '''    private = Path("outside")
    private.mkdir(mode=0o700)
    linked = src/"hardlink-write-base/data"
    os.link(linked, private/"outside-link")
    (src/"lab-exclude").mkdir()
    os.link(linked, src/"lab-exclude/ignored")
    (private/"denied").write_bytes(b"private")
    a=snapshot()''')
# A second test root with no directory mutations after A. Only in the shadow job.
if os.environ.get("MATRIX_QUIET") == "1":
    replace(fixture, "    a=snapshot()", '''    steady = src/"steady"/"branch"/"leaf"/"data"
    steady.parent.mkdir(parents=True)
    steady.write_bytes(payload)
    a=snapshot()''')
    replace(fixture, "    gap[:]=newbytes", '''    gap[:]=newbytes
    with steady.open("r+b") as f:
        quiet = mmap.mmap(f.fileno(), 0, access=mmap.ACCESS_WRITE, trackfd=False)
    quiet[:]=newbytes''')
    replace(fixture, "    gap.close()", "    gap.close()\n    quiet.close()")
# All restores are compared to the same frozen view, including the forced restore.
ver = "packaging/macos/profiles/verify_mutations.py"
replace(ver, 'if mode in ("forced","native",', 'if mode in ("forced","shadow","native",')
replace(ver, 'if rel.startswith("acl-"):row["acl"]=subprocess.check_output(["/bin/ls","-led",p],text=True).splitlines()[1:]', '''row["acl"]=acl(p)
        row.update(atime=s.st_atime_ns,birth=birth_ns(p),ctime=s.st_ctime_ns)''')
replace(ver, 'def manifest(root):', '''lib.acl_get_link_np.restype=c.c_void_p
lib.acl_to_text.restype=c.c_void_p
def birth_ns(p):
    # Darwin ATTR_CMN_CRTIME, packed timespec, FSOPT_NOFOLLOW.
    import struct
    req=struct.pack("=HHIIIII",5,0,0x200,0,0,0,0)
    buf=c.create_string_buffer(20)
    if lib.getattrlist(os.fsencode(p),req,buf,len(buf),1):
        raise OSError(c.get_errno(),"getattrlist birth")
    length,sec,nsec=struct.unpack("=Iqq",buf.raw)
    assert length==20 and 0<=nsec<1000000000
    return sec*1000000000+nsec

def acl(p):
    ptr=lib.acl_get_link_np(os.fsencode(p),0x100)
    if not ptr:
        if c.get_errno() == 2: return None
        raise OSError(c.get_errno(),"acl_get_link_np")
    try:
        text=lib.acl_to_text(c.c_void_p(ptr),None)
        if not text: raise OSError(c.get_errno(),"acl_to_text")
        try: return c.string_at(text).decode()
        finally: lib.acl_free(c.c_void_p(text))
    finally: lib.acl_free(c.c_void_p(ptr))

def manifest(root):''')
replace(ver, 'for p in sorted(root.rglob("*")):', '''for p in [root]+sorted(root.rglob("*")):''')
replace(ver, 'miss=check(expected,got)', '''full=check(expected,got)
(evidence_dir:=Path(os.environ["RUNNER_TEMP"])/"native-results").mkdir(exist_ok=True)
(evidence_dir/f"all-fields-{mode}.json").write_text(json.dumps(full,indent=2))
import collections
print("STRICT",mode,"mismatches",len(full),dict(collections.Counter(k for fields in full.values() for k in fields)),flush=True)
# Preserve the upstream assertions on the original fields. Record other times
# independently: a restore necessarily has a different status-change time.
for records in (expected,got):
    for row in records.values():
        for field in ("ctime","birth","atime"): del row[field]
miss=check(expected,got)''')
