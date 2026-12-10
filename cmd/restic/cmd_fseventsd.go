package main

import (
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"time"

	"github.com/restic/restic/internal/fsevents"
	"github.com/restic/restic/internal/global"
	"github.com/spf13/cobra"
)

type FSEventsDaemonOptions struct {
	SocketPath  string
	JournalPath string
	WatchPaths  []string
	Latency     time.Duration
}

func newFSEventsDaemonCommand(globalOptions *global.Options) *cobra.Command {
	var opts FSEventsDaemonOptions

	cmd := &cobra.Command{
		Use:   "fseventsd [flags]",
		Short: "Run or manage the macOS FSEvents change-tracking daemon (launchd + /.fseventsd)",
		Long: `
The "fseventsd" command subscribes to macOS CoreServices FSEventStream notifications
and journals dirty paths with their persistent 64-bit FSEventStreamEventId cursor
and volume UUID so crashes and reboots recover cleanly.

Subcommands:
  install    Register & start a persistent macOS launchd service (KeepAlive + RunAtLoad)
  uninstall  Unload and remove the macOS launchd service
  status     Inspect live daemon status, launchd registration, kernel EventID, and volume UUID
  replay     Directly query macOS's on-disk /.fseventsd database without a running daemon
`,
		GroupID:           cmdGroupAdvanced,
		DisableAutoGenTag: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if runtime.GOOS != "darwin" {
				return fmt.Errorf("fseventsd is only supported on macOS (darwin)")
			}
			return runFSEventsDaemon(cmd.Context(), opts)
		},
	}

	f := cmd.PersistentFlags()
	f.StringVar(&opts.SocketPath, "socket", fsevents.DefaultUserSocketPath(), "Unix domain socket path for backup client IPC")
	f.StringVar(&opts.JournalPath, "journal", fsevents.DefaultUserJournalPath(), "Crash-safe WAL path for persistent FSEventStream cursors")
	f.StringArrayVar(&opts.WatchPaths, "watch", []string{"/System/Volumes/Data/Users"}, "Paths to subscribe to via FSEventStreamCreate")
	f.DurationVar(&opts.Latency, "latency", 500*time.Millisecond, "CoreServices FSEvents coalescing latency")

	var systemWide bool
	installCmd := &cobra.Command{
		Use:               "install",
		Short:             "Register and start restic fseventsd as a persistent macOS launchd service",
		DisableAutoGenTag: true,
		RunE: func(_ *cobra.Command, _ []string) error {
			exe, err := os.Executable()
			if err != nil {
				return err
			}
			plistPath, err := fsevents.InstallLaunchdService(fsevents.LaunchdConfig{
				BinaryPath:  exe,
				SocketPath:  opts.SocketPath,
				JournalPath: opts.JournalPath,
				WatchPaths:  opts.WatchPaths,
				SystemWide:  systemWide,
			})
			if err != nil {
				return err
			}
			fmt.Fprintf(globalOptions.Term.OutputWriter(), "Installed and started launchd service: %s\n", plistPath)
			return nil
		},
	}
	installCmd.Flags().BoolVar(&systemWide, "system", false, "install system-wide LaunchDaemon in /Library/LaunchDaemons (requires root)")

	uninstallCmd := &cobra.Command{
		Use:               "uninstall",
		Short:             "Unload and remove the restic fseventsd macOS launchd service",
		DisableAutoGenTag: true,
		RunE: func(_ *cobra.Command, _ []string) error {
			plistPath, err := fsevents.UninstallLaunchdService(fsevents.LaunchdConfig{
				SystemWide: systemWide,
			})
			if err != nil {
				return err
			}
			fmt.Fprintf(globalOptions.Term.OutputWriter(), "Unloaded and removed launchd service: %s\n", plistPath)
			return nil
		},
	}
	uninstallCmd.Flags().BoolVar(&systemWide, "system", false, "remove system-wide LaunchDaemon from /Library/LaunchDaemons (requires root)")

	statusCmd := &cobra.Command{
		Use:               "status",
		Short:             "Show live fseventsd daemon, launchd registration, and kernel /.fseventsd state",
		DisableAutoGenTag: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			out := globalOptions.Term.OutputWriter()
			plistPath, installed := fsevents.LaunchdPlistInstalled(fsevents.LaunchdConfig{SystemWide: systemWide})
			curID := fsevents.GetCurrentEventID()
			var volUUID string
			if len(opts.WatchPaths) > 0 {
				volUUID, _ = fsevents.GetVolumeUUID(opts.WatchPaths[0])
			}
			client := fsevents.NewClient(opts.SocketPath)
			st, err := client.Status(cmd.Context())
			if globalOptions.JSON {
				payload := map[string]any{
					"socket":            opts.SocketPath,
					"launchd_installed": installed,
					"launchd_plist":     plistPath,
					"kernel_event_id":   curID,
					"volume_uuid":       volUUID,
					"daemon_running":    err == nil,
					"daemon":            st,
				}
				raw, _ := json.MarshalIndent(payload, "", "  ")
				fmt.Fprintln(out, string(raw))
				return nil
			}
			fmt.Fprintf(out, "Socket:            %s\n", opts.SocketPath)
			fmt.Fprintf(out, "Launchd installed: %v (%s)\n", installed, plistPath)
			fmt.Fprintf(out, "Kernel EventID:    %d\n", curID)
			if volUUID != "" {
				fmt.Fprintf(out, "Volume UUID:       %s\n", volUUID)
			}
			if err != nil {
				fmt.Fprintf(out, "Daemon status:     stopped (%v)\n", err)
				fmt.Fprintln(out, "Note: backups with --use-fsevents still read macOS /.fseventsd directly on disk when daemon is stopped.")
				return nil
			}
			fmt.Fprintf(out, "Daemon status:     running (pid=%d, mode=%s, history_done=%v, dirty=%d, last_id=%d)\n",
				st.PID, st.Mode, st.HistoryDone, st.DirtyCount, st.CurrentEventID)
			return nil
		},
	}
	statusCmd.Flags().BoolVar(&systemWide, "system", false, "check system-wide LaunchDaemon in /Library/LaunchDaemons")

	var sinceID uint64
	var sinceMinutes int
	replayCmd := &cobra.Command{
		Use:               "replay [paths...]",
		Short:             "Directly inspect coarse dirty paths from macOS /.fseventsd without a running daemon",
		DisableAutoGenTag: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			watch := args
			if len(watch) == 0 {
				watch = opts.WatchPaths
			}
			anchor := sinceID
			if anchor == 0 && sinceMinutes > 0 && len(watch) > 0 {
				id, err := fsevents.LookupEventIDBeforeTime(watch[0], time.Now().Add(-time.Duration(sinceMinutes)*time.Minute))
				if err != nil {
					return err
				}
				anchor = id
			}
			resp, err := fsevents.ReplayFromDisk(cmd.Context(), watch, anchor, "")
			if err != nil {
				return err
			}
			raw, _ := json.MarshalIndent(resp, "", "  ")
			fmt.Fprintln(globalOptions.Term.OutputWriter(), string(raw))
			return nil
		},
	}
	replayCmd.Flags().Uint64Var(&sinceID, "since", 0, "FSEventStreamEventId cursor to replay from")
	replayCmd.Flags().IntVar(&sinceMinutes, "since-minutes", 0, "look up event ID N minutes ago via FSEventsGetLastEventIdForDeviceBeforeTime")

	cmd.AddCommand(installCmd, uninstallCmd, statusCmd, replayCmd)
	return cmd
}
