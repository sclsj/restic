package main

import (
	"encoding/json"
	"fmt"

	"github.com/restic/restic/internal/apfs"
	"github.com/restic/restic/internal/global"
	"github.com/spf13/cobra"
)

func newAPFSSnapshotsCommand(globalOptions *global.Options) *cobra.Command {
	var volumePath string
	var mountBase string
	var deleteSnapshots bool

	cmd := &cobra.Command{
		Use:   "apfs-snapshots",
		Short: "Inspect or clean up pinned macOS APFS local snapshots",
		Long: `The "apfs-snapshots" command manages macOS APFS local snapshots created by
restic (--use-fs-snapshot), including pinned snapshots retained on interruption
(--keep-apfs-snapshot-on-error) when you decide to abandon a resumable backup.`,
		GroupID:           cmdGroupDefault,
		DisableAutoGenTag: true,
	}

	cmd.PersistentFlags().StringVar(&volumePath, "volume", apfs.DefaultDataVolume, "APFS volume path (default: /System/Volumes/Data)")
	cmd.PersistentFlags().StringVar(&mountBase, "mount-base", "/var/run/restic-apfs", "base directory for restic APFS snapshot mounts")

	listCmd := &cobra.Command{
		Use:               "list",
		Short:             "List APFS local snapshots and active restic mounts",
		DisableAutoGenTag: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			list, err := apfs.ListLocalSnapshots(cmd.Context(), volumePath, mountBase)
			if err != nil {
				return err
			}
			if globalOptions.JSON {
				raw, err := json.MarshalIndent(list, "", "  ")
				if err != nil {
					return err
				}
				fmt.Fprintln(globalOptions.Term.OutputWriter(), string(raw))
				return nil
			}
			if len(list) == 0 {
				fmt.Fprintf(globalOptions.Term.OutputWriter(), "No APFS local snapshots found on %s\n", volumePath)
				return nil
			}
			for _, info := range list {
				status := "unmounted"
				if info.Mounted {
					status = fmt.Sprintf("mounted at %s", info.MountPoint)
				}
				fmt.Fprintf(globalOptions.Term.OutputWriter(), "%s  [%s]\n", info.Name, status)
			}
			return nil
		},
	}

	cleanupCmd := &cobra.Command{
		Use:               "cleanup",
		Short:             "Unmount orphaned restic APFS snapshot mounts and optionally delete snapshots",
		DisableAutoGenTag: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cleaned, err := apfs.CleanupOrphanedSnapshots(cmd.Context(), volumePath, mountBase, deleteSnapshots)
			if len(cleaned) == 0 && err == nil {
				fmt.Fprintf(globalOptions.Term.OutputWriter(), "No orphaned APFS snapshot mounts found on %s\n", volumePath)
				return nil
			}
			for _, name := range cleaned {
				action := "unmounted"
				if deleteSnapshots {
					action = "unmounted & deleted"
				}
				fmt.Fprintf(globalOptions.Term.OutputWriter(), "%s: %s\n", action, name)
			}
			return err
		},
	}
	cleanupCmd.Flags().BoolVar(&deleteSnapshots, "delete", false, "also delete the underlying APFS local snapshots via tmutil deletelocalsnapshots")

	cmd.AddCommand(listCmd, cleanupCmd)
	return cmd
}
