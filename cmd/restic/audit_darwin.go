package main

import (
	"encoding/json"
	"fmt"
	"github.com/restic/restic/internal/apfs"
	"github.com/restic/restic/internal/archiver"
	"github.com/restic/restic/internal/fs"
	"github.com/restic/restic/internal/global"
	"github.com/spf13/cobra"
)

func addAuditCommand(root *cobra.Command, g *global.Options) {
	var journal, mount string
	var limit uint
	opts := BackupOptions{APFSSnapshotVolume: apfs.DefaultDataVolume, UseFsSnapshot: true, ExcludeOtherFS: true}
	cmd := &cobra.Command{
		Use: "apfs-audit", Short: "Compare selected regular-file metadata on an existing Data snapshot with a legacy WAL, offline",
		GroupID: cmdGroupAdvanced, Args: cobra.NoArgs, DisableAutoGenTag: true,
		RunE: func(c *cobra.Command, _ []string) error {
			if journal == "" || mount == "" {
				return fmt.Errorf("both --journal and --mount are required")
			}
			if err := opts.ExcludePatternOptions.ResolveFiles(); err != nil {
				return err
			}
			h, err := archiver.ReadLegacyHeader(journal)
			if err != nil {
				return err
			}
			targets := []string{apfs.DefaultDataVolume}
			if computeBackupSelectionFingerprint(opts, targets, targets...) != h.Selection {
				return fmt.Errorf("WAL selection mismatch, supply the original exclusions, sparse setting and cache base")
			}
			source, closePin, err := apfs.OpenAuditSource(c.Context(), mount, h.APFSSnapshotName, h.APFSSnapshotUUID)
			if err != nil {
				return err
			}
			defer closePin()
			var out struct {
				archiver.LegacyAudit
				Passed         bool
				FilterWarnings uint64
				Examples       []struct{ Kind, Path string } `json:",omitempty"`
			}
			warn := func(string, ...any) { out.FilterWarnings++ }
			patterns, err := opts.ExcludePatternOptions.CollectPatterns(warn)
			if err != nil {
				return err
			}
			var names []archiver.RejectByNameFunc
			if opts.cacheExclusionBase != "" {
				names = append(names, func(p string) bool { return fs.HasPathPrefix(opts.cacheExclusionBase, p) })
			}
			for _, pattern := range patterns {
				names = append(names, archiver.RejectByNameFunc(pattern))
			}
			names = appendMacFilters(names, opts, source, nil)
			filters, err := collectRejectFuncs(opts, targets, source, warn, nil)
			if err != nil {
				return err
			}
			sc := archiver.NewScanner(source)
			sc.SelectByName = archiver.CombineRejectByNames(names)
			sc.Select = archiver.CombineRejects(filters)
			out.LegacyAudit, err = archiver.AuditLegacyJournal(c.Context(), journal, h, *sc, func(kind, path string) {
				if uint(len(out.Examples)) < limit {
					out.Examples = append(out.Examples, struct{ Kind, Path string }{kind, path})
				}
			})
			out.Passed = err == nil && out.FilterWarnings == 0
			if encodeErr := json.NewEncoder(g.Term.OutputWriter()).Encode(out); encodeErr != nil {
				return encodeErr
			}
			if err != nil {
				return err
			}
			if out.FilterWarnings > 0 {
				return fmt.Errorf("exclusion warnings prevent a clean audit")
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&journal, "journal", "", "existing version 4 WAL to open read-only")
	f.StringVar(&mount, "mount", "", "existing read-only APFS snapshot mount")
	f.StringVar(&opts.cacheExclusionBase, "cache-base", "", "original restic cache base used for selection, never opened")
	f.UintVar(&limit, "max-examples", 0, "include up to this many discrepancy paths in the JSON report")
	opts.ExcludePatternOptions.Add(f)
	f.BoolVar(&opts.ExcludeCaches, "exclude-caches", false, "honor cache directory tags")
	f.BoolVar(&opts.ExcludeTMExcluded, "exclude-tm-excluded", true, "honor Time Machine exclusions")
	f.BoolVar(&opts.ExcludeCloudFiles, "exclude-cloud-files", false, "exclude cloud placeholders")
	f.BoolVar(&opts.APFSSparse, "apfs-sparse", true, "original sparse selection setting")
	f.StringVar(&opts.ExcludeLargerThan, "exclude-larger-than", "", "original file size limit")
	root.AddCommand(cmd)
}
