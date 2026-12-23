"""Disposable checkout only. Keep production planning, traversal and publication."""
from pathlib import Path
import os

assert os.getenv("GITHUB_ACTIONS") == "true"


def edit(file, old, new):
    p = Path(file)
    s = p.read_text()
    assert s.count(old) == 1, old
    p.write_text(s.replace(old, new))


snap = "internal/apfs/snapshot_darwin.go"
key = "func CreateOrResumeSnapshot(ctx context.Context, cfg SnapshotConfig) (*SnapshotHandle, error) {"
edit(snap, key, key + '''
    if os.Getenv("PIN") != "" {
        cfg.KeepOnInterrupt = true
        cfg.ExistingName, cfg.ExistingUUID = os.Getenv("END_NAME"), os.Getenv("END_UUID")
    }''')
key = "func (h *SnapshotHandle) MarkCompleted() {"
edit(snap, key, key + ' if os.Getenv("PIN") != "" { return };')
edit(snap, "return handle, nil", r'''fmt.Printf("ENDPOINT %s %s %s\n",handle.Name,handle.UUID,handle.MountPoint)
    return handle, nil''')
hist = "internal/fsevents/history_darwin.go"
edit(hist, '"runtime/cgo"', '"runtime/cgo"\n\t"os"')
key = "return replayHistory(ctx, paths, since, uuid, C.dev_t(st.Dev))"
edit(hist, key, r'''if root := os.Getenv("CONTROLLED"); root != "" {
        fmt.Println("CONTROLLED successful replay")
        return &IPCResponse{VolumeUUID:uuid,CurrentEventID:DataEventID(),HistoryDone:true,
            DirtyPaths: []DirtyEntry{{Path:root+"/sibling/beacon"},{Path:root+"/closed/data"}}},nil
    }
    resp,err := replayHistory(ctx, paths, since, uuid, C.dev_t(st.Dev))
    if resp != nil {
        fmt.Println("NATIVE replay",resp.HistoryDone,resp.FullScanRequired,len(resp.DirtyPaths),"since",since,"end",resp.CurrentEventID,"compactions",resp.HistoryCompactions)
        for _,e := range resp.DirtyPaths {
            if strings.HasPrefix(e.Path, os.Getenv("FIXTURE")+"/") || e.Path == os.Getenv("FIXTURE") || e.Path == apfsDataVolumePrefix {
                fmt.Println("EVENT",e.Path,e.MustScanSubDirs)
            }
        }
    }
    return resp,err''')
edit(hist, '"runtime/cgo"', '"runtime/cgo"\n\t"strings"')
key = 'next, err := dataCoverage.Baseline(cert, dataBaseline)'
edit("cmd/restic/cmd_backup.go", key, '''if p:=os.Getenv("RECHECK");p!="" { dataCoverage.RecheckParent(p+"/recheck/excluded") }
                ''' + key)
key = "treeNode, names, err := arch.dirToNodeAndEntries(snPath, dir, meta)"
edit("internal/archiver/archiver.go", key, 'fmt.Println("LISTED",dir)\n\t' + key)

# Measure overlap from callbacks before path grouping. Log only the synthetic subtree.
key = "p := C.GoString(paths[i])"
edit(hist, key, key + r'''
        if root := os.Getenv("FIXTURE"); root != "" && strings.HasPrefix(strings.TrimPrefix(p,"/"), strings.TrimPrefix(root,apfsDataVolumePrefix+"/")) {
            fmt.Println("RAW",p,"id",id,"boundary",hc.boundary,"newer",id>hc.boundary,"flags",fl)
        }''')
# Hold the certified source upper boundary at the pre-snapshot sample for every reader.
key = 'preSnapCursor = fsevents.DataEventID()'
edit("cmd/restic/cmd_backup.go",key,key + r'''
                if value:=os.Getenv("PIN_CURSOR"); value!="" {
                    if _,err:=fmt.Sscan(value,&preSnapCursor);err!=nil {panic(err)}
                }
                fmt.Println("BOUNDARY",preSnapCursor)''')

# Observe the unfiltered device history before starting the old backup. This
# command neither advances a saved cursor nor changes the replay implementation.
with Path(hist).open("a") as f:
    f.write(r'''
func ProbeFixtureWindow() {
    if os.Getenv("PROBE_WINDOW") != "1" { return }
    root := os.Getenv("FIXTURE")
    uuid,err:=GetVolumeUUID(apfsDataVolumePrefix)
    if err!=nil || root=="" { panic("missing synthetic volume") }
    for _,offset:=range []time.Duration{SnapshotTimeSafetyMargin,0} {
        since:=dataEventIDAt(time.Now().Add(-offset))
        resp,err:=ReplayDataVolume(context.Background(),[]string{apfsDataVolumePrefix},since,uuid)
        if err!=nil || resp==nil || resp.FullScanRequired || !resp.HistoryDone {
            fmt.Println("WINDOW unavailable",offset,since,err)
            os.Exit(2)
        }
        clean:=NewDirtyPathIndex(resp.DirtyPaths).ShouldSkipDir(root)
        fmt.Println("WINDOW",offset,since,"fixture quiet",clean,"paths",len(resp.DirtyPaths))
        if !clean { os.Exit(3) }
    }
    os.Exit(0)
}
''')

# Foreign FSEvents callbacks need the Go runtime's package initialization
# barrier to have completed. Starting a synchronous replay in init deadlocks.
main = "cmd/restic/main.go"
key = '"github.com/restic/restic/internal/feature"'
edit(main, key, key + '\n\t"github.com/restic/restic/internal/fsevents"')
edit(main, "func main() {", "func main() {\n\tfsevents.ProbeFixtureWindow()")
