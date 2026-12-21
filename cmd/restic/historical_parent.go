package main

import (
	"slices"

	"github.com/restic/restic/internal/archiver"
	"github.com/restic/restic/internal/data"
)

// A v4 journal predates the parent ID. Reject conflicts with the evidence
// the published snapshot does retain. A resumed backup can finish days
// after the original capture, so never anchor replay at its publication.
func historicalScopeMatches(h archiver.ResumeHeader, repoID, selection string, excludes []string, parent *data.Snapshot) bool {
	return h.RepoID == repoID && h.Selection == selection && parent != nil &&
		slices.Equal(parent.Excludes, excludes) && parent.Summary != nil &&
		!parent.Summary.BackupEnd.Before(h.StartedAt)
}
