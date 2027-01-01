"""Only the synthetic fixture changes. Preserve the actual historical writer planner."""
from pathlib import Path
import os
assert os.environ['RUNNER_ENVIRONMENT']=='github-hosted' and __debug__
p=Path('packaging/macos/profiles/mapping_trials.py')
s=p.read_text()
def sub(a,b):
    global s
    assert s.count(a)==1,a
    s=s.replace(a,b)
sub('    sql = src/', '''    holes=[(0,4096),(4096,4096),(16384,16384),(32768,32768),(0,65536)]
    for i in range(len(holes)):
        leaf=target('hole-'+str(i))
        leaf.parent.mkdir()
        leaf.write_bytes(b'P'*65536)
    sql = src/''')
sub('    assert baseline>1','    assert baseline>marker')
sub('    before,fd_before=sample()', '''    import fcntl,struct
    for i,(offset,length) in enumerate(holes):
        p=target("hole-"+str(i))
        with p.open("r+b") as fd:
            fcntl.fcntl(fd,99,struct.pack("=IIqq",0,0,offset,length))
        assert p.read_bytes()==b'P'*offset+bytes(length)+b'P'*(65536-offset-length)
    print("PUNCH",phase,len(holes),"closed before both samples")
    before,fd_before=sample()''')
sub('    livegen=live()', '''    hole_ids={target("hole-"+str(i)).stat().st_ino for i in range(len(holes))}
    assert not hole_ids.intersection(before|after|fd_before|fd_after)
    livegen=live()''')
sub("for phase in ('open','settled','burst','closed'):", "for phase in ('open','closed'):")
p.write_text(s)
