package fsevents

import (
	"context"
	"fmt"
	"time"
)

// Publication describes the observed outcome of a backup after both snapshot
// publication and worker shutdown. It is deliberately independent of the
// daemon, filesystem and repository implementations.
type Publication struct {
	SnapshotID string
	SnapshotTime time.Time
	Selection string
	Plan ResolveResult
	SourceComplete bool
	WorkersComplete bool
	Published bool
	DryRun bool
	CoverageVerified bool
}

// Certificate produces a positive certificate only after a complete, real
// publication with verified coverage. Incomplete snapshots need no positive
// certificate: parent identity matching makes absence a safe fallback.
func (p Publication) Certificate() (CursorState,bool) {
	if !p.Published || !p.SourceComplete || !p.WorkersComplete || p.DryRun ||
		!p.CoverageVerified || p.SnapshotID=="" || p.Selection=="" ||
		p.Plan.NextCursor==0 || p.Plan.VolumeUUID=="" {
		return CursorState{},false
	}
	return CursorState{
		BaselineVersion:BaselineVersion,
		Selection:p.Selection,
		EventID:p.Plan.NextCursor,
		VolumeUUID:p.Plan.VolumeUUID,
		SnapshotID:p.SnapshotID,
		SnapshotTime:p.SnapshotTime,
		Mode:string(p.Plan.Mode),
	},true
}

// PublishBaseline persists the certificate before allowing any optional daemon
// pruning. A lost acknowledgement or failed local write never authorizes pruning.
func PublishBaseline(ctx context.Context,p Publication, persist func(CursorState)error, prune func(context.Context,uint64)error) error {
	cert,ok:=p.Certificate()
	if !ok || persist==nil {return nil}
	if err:=persist(cert);err!=nil {
		return fmt.Errorf("persist baseline certificate: %w",err)
	}
	// An untrusted plan cannot justify pruning beyond the certified boundary.
	if prune!=nil && p.Plan.UsedDaemon && p.Plan.ShouldCommitID>0 && p.Plan.ShouldCommitID<=cert.EventID {
		if err:=prune(ctx,p.Plan.ShouldCommitID);err!=nil {
			return fmt.Errorf("notify daemon of committed cursor: %w",err)
		}
	}
	return nil
}
