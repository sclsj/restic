package fsevents

import "fmt"

// Optional IPC diagnostics. FullScanRequired remains authoritative for old
// clients. Only local, known strings may be printed from the socket.
const (
	failureWrapped    = "event IDs wrapped"
	failureKernelDrop = "kernel dropped events"
	failureUserDrop   = "user-space dropped events"
	failureRoot       = "watch root changed"
	failureMount      = "mount topology changed"
	failureZeroID     = "zero event ID"
	failureEmptyPath  = "empty event path"
	failureJournal    = "journal write failed"
)

func coverageRejection(resp *IPCResponse, uuid string, current, since uint64, targets []string, daemon bool) string {
	if resp == nil {
		return "missing response"
	}
	switch resp.CoverageFailure {
	case "":
	case failureWrapped, failureKernelDrop, failureUserDrop, failureRoot, failureMount, failureZeroID, failureEmptyPath, failureJournal:
		return resp.CoverageFailure
	default:
		return "unknown history failure"
	}
	switch {
	case resp.VolumeUUID != uuid:
		return "volume identity mismatch"
	case !resp.HistoryDone:
		return "historical replay incomplete"
	case resp.CurrentEventID < current || resp.CurrentEventID < since:
		return fmt.Sprintf("delivery watermark %d behind required boundary %d", resp.CurrentEventID, max(current, since))
	case daemon && resp.MinEventID > since:
		return fmt.Sprintf("retained history starts at %d after parent cursor %d", resp.MinEventID, since)
	case daemon && !coversTargets(resp.WatchPaths, targets):
		return "watch roots do not cover targets"
	case resp.FullScanRequired:
		return "full scan requested"
	}
	return ""
}
