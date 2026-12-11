package apfs

import "github.com/restic/restic/internal/fsevents"

// SnapshotDiffBaselineMatches refuses legacy, incomplete, mismatched or
// unbound certificates. APFS UUID existence and mount identity are verified
// independently by CreateOrResumeSnapshot.
func SnapshotDiffBaselineMatches(s fsevents.CursorState,parent,selection,volume string)bool{
	return s.BaselineVersion==fsevents.BaselineVersion && !s.Incomplete &&
		parent!=""&&selection!=""&&volume!=""&&s.SnapshotID==parent&&s.Selection==selection&&s.VolumeUUID==volume&&
		s.APFSSnapshotName!=""&&s.APFSSnapshotUUID!=""
}
