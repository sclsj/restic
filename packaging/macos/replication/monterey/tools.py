from pathlib import Path
def replace(p,a,b):
    f=Path(p)
    s=f.read_text()
    assert s.count(a)==1,a
    f.write_text(s.replace(a,b))
replace('internal/fsevents/history_darwin.go','//export goFSEventsHistoryCallback','''var LabStop, LabRecords uint64
var LabLoss bool
var LabWindow = make(map[string]bool)
//export goFSEventsHistoryCallback''')
replace('internal/fsevents/history_darwin.go','hc.collectEvent(id, fl, p)','''if fl&(FlagEventIdsWrapped|FlagKernelDropped|FlagUserDropped|FlagRootChanged)!=0 {LabLoss=true}
        if p!="" && id>hc.boundary && id<=LabStop {
            LabRecords++
            if len(LabWindow)<500000 {LabWindow[apfsDataVolumePrefix+"/"+strings.TrimPrefix(p,"/")]=true} else {LabLoss=true}
        }
        hc.collectEvent(id, fl, p)''')
replace('internal/fsevents/history_darwin.go','"runtime/cgo"','"runtime/cgo";"strings"')
Path('internal/apfs/lab_darwin.go').write_text('''package apfs
func LabCommon(n *NativeChanges,r *ReplicationChanges)int{
 c:=0;for _,id:=range r.ids{if n.Contains(id){c++}};return c
}
func LabGuard(frozen,live string,id uint64,h *SnapshotHandle)(bool,bool){
 f,l:=sampleGeneration(frozen),sampleGeneration(live)
 s:=snapshotFile{deviceID:h.deviceID,archiveDeviceID:h.sourceDeviceID,frozen:f,live:l}
 return s.VetoParentReuse(id),l.inode==0||f.inode==0
}
''')
replace('cmd/restic/cmd_backup.go','apfsHandle, err = apfs.CreateOrResumeSnapshot','''if opts.Resume || resumeSnapUUID!="" || resumeSnapName!="" || len(targets)!=1 || !strings.HasPrefix(targets[0],"/private/tmp/idxmon.") || filepath.Clean(targets[0])!=targets[0] || strings.Count(targets[0],"/")!=5 || !strings.HasSuffix(targets[0],"/fixture/src") || os.Getenv("LAB_NAME")=="" || os.Getenv("LAB_UUID")=="" || opts.APFSSnapshotVolume!=apfs.DefaultDataVolume { return fmt.Errorf("requires pinned lab fixture") }
        apfsHandle, err = apfs.CreateOrResumeSnapshot''')
replace('cmd/restic/cmd_backup.go','ExistingName:    resumeSnapName,','ExistingName:    os.Getenv("LAB_NAME"),')
replace('cmd/restic/cmd_backup.go','ExistingUUID:    resumeSnapUUID,','ExistingUUID:    os.Getenv("LAB_UUID"),')
