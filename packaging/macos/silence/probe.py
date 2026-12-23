"""Synthetic APFS published-tree comparisons and independent FD census counterexamples."""
import hashlib
import json
import mmap
import os
from pathlib import Path
import re
import shutil
import sqlite3
import stat
import subprocess as sp
import sys
import tempfile
import time
import traceback

assert __debug__ and sys.platform == 'darwin' and os.geteuid() == 0
assert os.getenv('RESTIC_EPHEMERAL_MAC') == '1'
tools, probe = Path(sys.argv[1]), sys.argv[2]
root = Path(tempfile.mkdtemp(dir='/private/tmp'))
os.chdir(root)
data = Path('/System/Volumes/Data')
src = Path(tempfile.mkdtemp(prefix='restic-silent-', dir=data if probe != 'enumeration' else root))
cases = 'append overwrite restored mapped detached hard sibling recheck closed metadata hot'.split()
for name in cases + ['alias', 'sql']:
    (src/name).mkdir()
    if name in cases:
        (src/name/'data').write_bytes(b'A'*4096)
os.link(src/'hard/data', src/'alias/link')
(src/'sibling/beacon').write_bytes(b'0')
handles = {k: open(src/k/'data', 'r+b', buffering=0) for k in cases if k not in ('closed','metadata')}
maps = {k: mmap.mmap(handles[k].fileno(), 0, access=mmap.ACCESS_WRITE, trackfd=False)
        for k in ('mapped','detached','hot')}
handles.pop('detached').close()
# A mapping already dirtied before the baseline can behave differently
# from the first store to a clean mapping.
maps['hot'][:] = b'H'*4096
maps['hot'].flush()
handles.pop('hot').close()
db = sqlite3.connect(src/'sql/db')
assert db.execute('pragma journal_mode=wal').fetchone()[0] == 'wal'
db.execute('pragma wal_autocheckpoint=0')
db.execute('create table t(k)')
db.commit()


def mutate():
    for k, f in handles.items():
        if k == 'mapped':
            continue
        before = os.fstat(f.fileno())
        if k == 'append':
            f.seek(0, 2)
        f.write(b'B'*4096)
        if k == 'restored':
            os.utime(f.fileno(), ns=(before.st_atime_ns, before.st_mtime_ns))
        os.fsync(f.fileno())
    for m in maps.values():
        m[:] = b'M'*4096
        if m is not maps['hot']:
            m.flush()
    db.execute('insert into t values(123)')
    db.commit()
    (src/'closed/data').write_bytes(b'C'*4096)
    (src/'sibling/beacon').write_bytes(b'1')
    os.chmod(src/'metadata/data', 0o600)
    sp.run(['xattr','-w','org.restic.silence','changed',src/'metadata/data'], check=True)


def census(label, pids):
    p = sp.run(['/usr/sbin/lsof','-nP','-a','-p',','.join(map(str,pids)),'-Fpfain'],
               capture_output=True, text=True)
    assert p.returncode == 0, p.stderr
    row, writable, rows = {}, set(), []
    for line in p.stdout.splitlines():
        if line.startswith('f'):
            row = {}
        row[line[:1]] = line[1:]
        if line.startswith('n'+str(src)+'/'):
            name = line[2+len(str(src)):]
            rows.append([name,row.get('f'),row.get('a'),row.get('i')])
            if row.get('f','').isdigit() and row.get('a') in ('w','u'):
                writable.add(name)
    print(label, json.dumps(dict(records=rows, writable=sorted(writable), warnings=bool(p.stderr))))
    return writable


if probe == 'enumeration':
    me = [os.getpid()]
    before = census('before',me)
    assert 'overwrite/data' in before
    mutate()
    os.rename(src/'overwrite/data',src/'overwrite/moved')
    child = sp.Popen([sys.executable,'-c', """import sys,os
f=open(sys.argv[1],'wb',buffering=0)
f.write(b'between'); os.fsync(f.fileno())
print('ready',flush=True); input()""",src/'child'],stdin=sp.PIPE,stdout=sp.PIPE,text=True)
    assert child.stdout.readline().strip() == 'ready'
    partial = census('partial PID set',me)
    during = census('both PIDs',me+[child.pid])
    child.communicate('\n',timeout=10)
    after = census('after exit',me)
    assert 'child' in during and 'child' not in before | partial | after
    assert (src/'detached/data').read_bytes() == b'M'*4096
    assert (src/'alias/link').read_bytes() == b'B'*4096
    print('uncovered by either endpoint census', sorted(
        {'child','alias/link','hard/data','detached/data','closed/data','metadata/data'} - (before | after)))
    print('renamed since first census', 'overwrite/moved' not in before, 'same inode aliases',
          os.path.samefile(src/'hard/data',src/'alias/link'))
    sys.exit(0)

old, new = tools/'old', tools/'new'
env = dict(PATH=os.environ['PATH'], HOME='/var/root', RESTIC_REPOSITORY=str(root/'repo'),
           RESTIC_CACHE_DIR=str(root/'cache'), RESTIC_PASSWORD='synthetic-silence', FIXTURE=str(src))
flags = ['--no-scan','--use-fs-snapshot','--one-file-system','--fsevents-autostart=false',
         '--exclude-tm-excluded=false','--exclude',str(data)+'/*','--exclude','!'+str(src),
         '--apfs-clone-dedupe=false']
bootstrap = ['--use-fsevents','--fsevents-bootstrap']
wal = root/'history.wal'
errors = []


def run(*args, **extra):
    p = sp.run(args, env=dict(env, **extra), text=True, stdout=sp.PIPE, stderr=sp.STDOUT)
    if p.returncode:
        print(p.stdout)
        raise RuntimeError(f'{args[1]} exit {p.returncode}')
    return p.stdout


def snapshots():
    return {s['id']:s for s in json.loads(run(new,'snapshots','--json'))}


def backup(label, parent, options, **extra):
    print('START',label)
    before = snapshots()
    if label == 'legacy':
        wal.touch(mode=0o600)
        os.link(wal,'active.wal')
        args = ['--resume-journal','active.wal']
    else:
        args = ['--resume=false'] + (['--parent',parent] if parent else [])
    log = run(old if label == 'legacy' else new,'backup',*flags,*args,*options,data,**extra)
    print(log)
    after = snapshots()
    sid, = after.keys() - before.keys()
    snap = after[sid]
    assert snap.get('parent') == parent, snap
    plans = re.findall(r'fsevents \[([^]]+)\]',log)
    selected = plans[-1] if plans else 'ordinary'
    if 'historical replay invalidated' in log and selected == 'parent-scan':
        selected = 'historical'
    print('PUBLISHED',label,sid,snap['tree'],selected,snap['summary']['total_files_processed'])
    expected = dict(legacy='ordinary',certify='parent-scan',force='full-scan-fallback',
                    strict='parent-scan',historical='historical',certified='disk-history',closed='disk-history',ordinary='ordinary')
    if selected != expected[label]:
        errors.append((label,'unexpected mode',selected))
    return sid,log


def manifest(path):
    result, links = {}, {}
    for f in sorted(path.rglob('*')):
        s = f.lstat()
        rel = str(f.relative_to(path))
        row = dict(mode=s.st_mode,uid=s.st_uid,gid=s.st_gid,mtime=s.st_mtime_ns)
        if stat.S_ISREG(s.st_mode):
            row.update(sha256=hashlib.sha256(f.read_bytes()).hexdigest(),size=s.st_size,
                       link=links.setdefault((s.st_dev,s.st_ino),rel),nlink=s.st_nlink)
        if rel == 'metadata/data':
            a = sp.run(['xattr','-p','org.restic.silence',f],capture_output=True)
            row['xattr'] = a.stdout.hex()
        result[rel] = row
    assert 'append/data' in result
    return result


def restore(label,sid):
    dest = root/label
    run(new,'restore',sid,'--target',dest,'--verify')
    folder, = dest.rglob(src.name)
    raw = manifest(folder)
    # Open separate copies only after measuring bytes. Exercise recovery both
    # with the archived shared-memory file and with a regenerated WAL index.
    expected = [] if label in ('legacy','certify') else [(123,)]
    for rebuild in (False,True):
        folder_copy = root/(label+'-sql-'+str(rebuild))
        shutil.copytree(folder/'sql',folder_copy)
        if rebuild:
            (folder_copy/'db-shm').unlink(missing_ok=True)
        try:
            con = sqlite3.connect(folder_copy/'db')
            rows = con.execute('select k from t').fetchall()
            check = con.execute('pragma integrity_check').fetchall()
            con.close()
            print('SQLITE',label,'rebuilt_shm',rebuild,'rows',rows,'integrity',check)
            if rows != expected or check != [('ok',)]:
                errors.append((label,'SQLite recovery',rebuild,rows,check))
        except sqlite3.Error as e:
            errors.append((label,'SQLite error',rebuild,str(e)))
            traceback.print_exc()
    return raw


def compare(label, got, ref):
    delta = {k: [a for a in got.get(k,{}).keys() | ref.get(k,{}).keys()
                 if got.get(k,{}).get(a) != ref.get(k,{}).get(a)]
             for k in sorted(got.keys() | ref.keys()) if got.get(k) != ref.get(k)}
    print('DIFF',label,json.dumps(delta))
    if delta:
        errors.append((label,delta))
    return delta


if probe == 'controlled':
    controls = sp.run([tools/'oracle','-test.v','-test.run=^TestSilenceOracleControls$'],
                      env=dict(env,SILENCE_CONTROLS='1'),stdout=sp.PIPE,stderr=sp.STDOUT,text=True)
    print(controls.stdout)
    for case in ('mode','links'):
        for kind in ('blobs','logical'):
            result = re.search(r'--- (PASS|FAIL): TestSilenceOracleControls/'+case+'/'+kind+r' ',controls.stdout)
            if not result:
                errors.append(('invalid oracle control',case,kind))
            else:
                print('CONTROL', case,kind,'MISSED' if result[1]=='PASS' else 'REJECTED')

run(old,'init')
if probe == 'settled':
    # A timestamp lookup can lag actual event delivery by minutes. Require
    # quiet replay from both real candidate boundaries, without discarding
    # older events or seeding the backup with a hand-picked cursor.
    for attempt in range(24):
        if attempt % 4 == 0:
            # Closed synthetic names outside the selection encourage the
            # device journal to advance on an otherwise idle hosted Mac.
            anchors = root/f'anchors-{attempt}'
            anchors.mkdir()
            for n in range(8000):
                (anchors/str(n)).touch()
        time.sleep(20)
        check = sp.run([new],env=dict(env,PROBE_WINDOW='1'),stdout=sp.PIPE,
                       stderr=sp.STDOUT,text=True,timeout=50)
        print('PREFLIGHT',attempt,check.returncode,
              [line for line in check.stdout.splitlines() if line.startswith('WINDOW')])
        if check.returncode == 0 and check.stdout.count('fixture quiet true') == 2:
            break
        if check.returncode not in (2,3):
            raise RuntimeError(check.stdout[-500:])
    else:
        raise RuntimeError('setup events did not age out of both replay windows')
elif probe == 'native':
    # Get creation events outside the 60 s historical rewind and the
    # device journal's overlap batch. Keep every writer open throughout.
    print('AGE setup for 100 s with unrelated closed-file anchors')
    for i in range(20):
        (root/f'anchor-{i}').write_bytes(b'anchor')
        time.sleep(5)
legacy,_ = backup('legacy',None,[])
walhash = hashlib.sha256(wal.read_bytes()).digest()
time.sleep(3)
cert,cert_log = backup('certify',legacy,bootstrap,RECHECK=str(src),PIN='1')
baseline, = (root/'cache').glob('restic-data-events-*.enc')
saved = baseline.read_bytes()
compare('parent equivalence',restore('legacy',legacy),restore('certify',cert))
time.sleep(3)
def identities(folder):
    result = {}
    for k in ['sql/db-shm','sql/db-wal','hot/data','mapped/data','detached/data','restored/data']:
        f = folder/k
        st = f.stat()
        result[k] = (st.st_ino,st.st_size,st.st_mtime_ns,st.st_ctime_ns,hashlib.sha256(f.read_bytes()).hexdigest())
    return result


cert_mount = re.search(r'ENDPOINT (\S+) (\S+) (\S+)',cert_log)[3]
original = identities(Path(cert_mount)/src.name)
mutate()
time.sleep(3)
force,log = backup('force',None,['--force','--use-fsevents'],PIN='1')
endpoint = re.search(r'ENDPOINT (\S+) (\S+) (\S+)',log).groups()
name,uuid,mount = endpoint
env.update(PIN='1',END_NAME=name,END_UUID=uuid,PIN_CURSOR=re.search(r'BOUNDARY (\d+)',log)[1])
if probe == 'controlled':
    env.update(CONTROLLED=str(src))
truth = manifest(Path(mount)/src.name)
for k, vals in identities(Path(mount)/src.name).items():
    print('IDENTITY',k,'same_inode_size_mtime_ctime',original[k][:4]==vals[:4],
          'same_bytes',original[k][4]==vals[4])
assert truth['append/data']['size'] == 8192 and truth['metadata/data']['xattr']
assert truth['detached/data']['sha256'] == hashlib.sha256(b'M'*4096).hexdigest()
reference = restore('force',force)
force_tree = snapshots()[force]['tree']
compare('force vs mounted source',reference,truth)
for label,parent,opts in [('ordinary',legacy,[]),('strict',legacy,bootstrap),
                          ('historical',legacy,bootstrap+['--fsevents-bootstrap-wal',wal]),
                          ('certified',cert,['--use-fsevents']),
                          ('closed',cert,['--use-fsevents'])]:
    try:
        if label == 'closed':
            if probe not in ('native','settled'):
                continue
            # Same frozen endpoint. Only the event stream can gain close/unmap
            # invalidations. SQLite close may remove the *live* WAL.
            for m in maps.values():
                m.close()
            for f in handles.values():
                f.close()
            db.close()
            (root/'after-close').write_bytes(b'anchor')
            time.sleep(6)
        baseline.unlink(missing_ok=True)
        if label in ('certified','closed'):
            baseline.write_bytes(saved)
            baseline.chmod(0o600)
        sid,log = backup(label,parent,opts)
        assert re.search(r'ENDPOINT (\S+) (\S+) (\S+)',log).groups()[:2] == endpoint[:2]
        listed = {Path(p).name for p in re.findall(r'LISTED (\S+)',log)}
        print('VISITED',label,sorted(listed))
        if label == 'certified' and probe == 'controlled':
            if 'overwrite' in listed or not {'sibling','recheck'} <= listed or 'CONTROLLED' not in log:
                errors.append((label,'silent or positive control traversal unexpected'))
        if label == 'certified' and probe == 'settled':
            if 'overwrite' in listed or 'NATIVE replay true false' not in log:
                errors.append((label,'silent traversal precondition not established'))
        same_tree = snapshots()[sid]['tree'] == force_tree
        print('ROOT EQUAL',label,same_tree)
        if not same_tree:
            errors.append((label,'different published tree'))
        oracle = sp.run([tools/'oracle','-test.v','-test.run=^TestSilencePublishedOracle$'],
                        env=dict(env,RESTIC_TEST_PASSWORD=env['RESTIC_PASSWORD'],SILENCE_REF=force,
                                 SILENCE_GOT=sid),stdout=sp.PIPE,stderr=sp.STDOUT,text=True)
        print(oracle.stdout)
        delta = compare(label,restore(label,sid),reference)
        for kind in ('blobs','logical'):
            result = re.search(r'--- (PASS|FAIL): TestSilencePublishedOracle/'+kind+r' ',oracle.stdout)
            print('ORACLE',label,kind,result[1] if result else 'missing','missed difference',
                  bool(delta and result and result[1]=='PASS'))
            if not result:
                errors.append((label,'oracle did not run',kind))
        if 'oracle ready' not in oracle.stdout or (oracle.returncode and not delta):
            errors.append((label,'oracle failure or additional difference'))
    except Exception:
        traceback.print_exc()
        errors.append((label,'incomplete'))
assert hashlib.sha256(wal.read_bytes()).digest() == walhash
print(run(new,'check','--read-data'))
print('RESULT',json.dumps(errors))
sys.exit(bool(errors))
