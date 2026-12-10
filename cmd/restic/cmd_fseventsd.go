package main

import (
	"fmt"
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

func newFSEventsDaemonCommand(_ *global.Options) *cobra.Command {
	var opts FSEventsDaemonOptions

	cmd := &cobra.Command{
		Use:   "fseventsd [flags]",
		Short: "Run the macOS FSEvents change-tracking daemon for fast incremental backups",
		Long: `
The "fseventsd" command subscribes to macOS CoreServices FSEventStream notifications
and journals dirty paths with their persistent 64-bit FSEventStreamEventId cursor.

When paired with "restic backup --use-fsevents --use-fs-snapshot", incremental backups
only inspect paths modified since the last snapshot, eliminating deep directory scans.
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

	f := cmd.Flags()
	f.StringVar(&opts.SocketPath, "socket", fsevents.DefaultSocketPath, "Unix domain socket path for backup client IPC")
	f.StringVar(&opts.JournalPath, "journal", fsevents.DefaultJournalPath, "Crash-safe WAL path for persistent FSEventStream cursors")
	f.StringArrayVar(&opts.WatchPaths, "watch", []string{"/System/Volumes/Data/Users"}, "Paths to subscribe to via FSEventStreamCreate")
	f.DurationVar(&opts.Latency, "latency", 500*time.Millisecond, "CoreServices FSEvents coalescing latency")

	return cmd
}
