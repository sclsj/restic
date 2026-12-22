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
		Short:             "Unmount orphaned restic APFS snapshot mounts",
		DisableAutoGenTag: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cleaned, err := apfs.CleanupOrphanedSnapshots(cmd.Context(), volumePath, mountBase)
			if len(cleaned) == 0 && err == nil {
				fmt.Fprintf(globalOptions.Term.OutputWriter(), "No orphaned APFS snapshot mounts found on %s\n", volumePath)
				return nil
			}
			for _, name := range cleaned {
				fmt.Fprintf(globalOptions.Term.OutputWriter(), "%s: unmounted\n", name)
			}
			return err
		},
	}

	diffCmd := &cobra.Command{
		Use:               "diff OLD_MOUNT NEW_MOUNT",
		Short:             "Inspect two existing read-only Data snapshot mounts using the experimental native APFS diff",
		Args:              cobra.ExactArgs(2),
		DisableAutoGenTag: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if volumePath != apfs.DefaultDataVolume {
				return fmt.Errorf("native diff requires the Data volume")
			}
			stats, err := apfs.InspectNative(cmd.Context(), args[0], args[1])
			if err != nil {
				return err
			}
			if globalOptions.JSON {
				return json.NewEncoder(globalOptions.Term.OutputWriter()).Encode(stats)
			}
			fmt.Fprintf(globalOptions.Term.OutputWriter(), "APFS XID %d -> %d: %d new, %d modified, %d deleted, %d unresolved IDs, %d paths, %d extra link names across both views\n", stats.EarlierXID, stats.LaterXID, stats.Added, stats.Modified, stats.Deleted, stats.Unresolved, stats.Paths, stats.ExtraLinks)
			return nil
		},
	}
	cmd.AddCommand(listCmd, cleanupCmd, diffCmd)
	return cmd
}
