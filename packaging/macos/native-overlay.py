"""Instrument private calls only in the GitHub Actions test binary."""
from pathlib import Path
import os, json, platform, subprocess

assert __debug__ and os.environ["GITHUB_ACTIONS"]=="true" and platform.machine()=="arm64"
out=Path(os.environ["RUNNER_TEMP"])
src=Path("internal/apfs/native_diff_darwin.go").resolve()
build=subprocess.check_output(["sw_vers","-buildVersion"],text=True).strip()
assert build.startswith(("24","25")) and build.isalnum()
s=src.read_text()
assert s.count('build != "21G651"')==1
s=s.replace('build != "21G651"', 'build != "'+build+'" || os.Getenv("RESTIC_EPHEMERAL_MAC")!="1" || os.Getenv("GITHUB_ACTIONS")!="true"')
s=s.replace('import "C"','import "C"\nimport ("time";"os")')
# Measure the complete kernel stream even if the production planner later
# declines this pair. Buffer each page once, without replaying the kernel.
before='result, err := buildNativePlan(ctx, a, b, page,'
assert s.count(before)==1
s=s.replace(before,"""
    type sample struct{ in,out uint64; records []nativeRecord }
    var pages []sample
    var cursor,last uint64
    rawStart:=time.Now()
    var total [4]int
    for {
        if err:=ctx.Err(); err!=nil{return nil,err}
        rows,next,err:=page(cursor)
        if err!=nil{return nil,err}
        for _,r:=range rows {
            if r.id<=last || r.kind<1 || r.kind>3 {return nil,fmt.Errorf("invalid native stream")}
            last=r.id
            total[r.kind]++
        }
        pages=append(pages,sample{cursor,next,rows})
        if len(rows)<nativeBatch{break}
        if next!=last||next<=cursor||len(pages)>4096{return nil,fmt.Errorf("invalid cursor or capacity exceeded")}
        cursor=next
    }
    fmt.Printf("KERNEL ms=%.3f pages=%d added=%d modified=%d deleted=%d\\n",float64(time.Since(rawStart))/1e6,len(pages),total[1],total[2],total[3])
    replay:=func(c uint64)([]nativeRecord,uint64,error){
        if len(pages)==0||pages[0].in!=c{return nil,0,fmt.Errorf("invalid page replay")}
        p:=pages[0];pages=pages[1:];return p.records,p.out,nil
    }
    result, err := buildNativePlan(ctx, a, b, replay,""")
overlay=out/"native_host_darwin.go"
overlay.write_text(s)
(out/"native_overlay.json").write_text(json.dumps({"Replace":{str(src):str(overlay)}}))

# Annotate paths whose event IDs actually postdate the fixture-setup barrier.
# Never narrow the real restic replay. This is an independent diagnostic control.
hist = Path('internal/fsevents/history_darwin.go').resolve()
h = hist.read_text()
key = "hc.collectEvent(id, fl, p)"
assert h.count(key)==1
h = h.replace(key, key + """
        if id > ProbeAnchor && fl & FlagHistoryDone == 0 && p != "" {
            ProbeEvents = append(ProbeEvents, DirtyEntry{Path: "/System/Volumes/Data/"+p, MustScanSubDirs:true})
        }""")
h += """
var ProbeAnchor uint64
var ProbeEvents []DirtyEntry
"""
capture=out/"native_history_darwin.go"
capture.write_text(h)
(out/"native_overlay.json").write_text(json.dumps({"Replace":{str(src):str(overlay),str(hist):str(capture)}}))

# In the synthetic mixed walk, retain the event veto as well as the ID veto.
# Populated NativeWalkIDs already disables all subtree skipping. This overlay
# keeps the production CLI unchanged and avoids forcing every file by default.
arch=Path('internal/archiver/archiver.go').resolve()
source=arch.read_text()
key="eventClean = index == nil && !changed && canReuseParentFile"
assert source.count(key)==1
# An optional guard can veto an ordinary file reuse. No guard can make a dirty file clean.
point="type Options struct {"
reuse="if previous != nil && !arch.Options.ForceReadFiles && eventClean && !fileChanged(fi, previous, arch.ChangeIgnoreFlags) {"
assert source.count(point)==source.count(reuse)==1
source=source.replace(point,point+"\n    ProbeReuse func(string,uint64) bool")
source=source.replace(reuse,reuse[:-2]+" && (arch.Options.ProbeReuse == nil || arch.Options.ProbeReuse(abstarget,fi.Inode)) {")
variant=out/"mixed_walk.go"
variant.write_text(source.replace(key,"eventClean = eventClean && !changed && canReuseParentFile"))
(out/"native_overlay.json").write_text(json.dumps({"Replace":{str(src):str(overlay),str(hist):str(capture),str(arch):str(variant)}}))
