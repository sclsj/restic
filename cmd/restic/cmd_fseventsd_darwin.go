//go:build darwin && cgo

package main

import (
	"context"

	"github.com/restic/restic/internal/fsevents"
)

func runFSEventsDaemon(ctx context.Context, opts FSEventsDaemonOptions) error {
	d, err := fsevents.NewDaemon(fsevents.DaemonConfig{
		SocketPath:  opts.SocketPath,
		JournalPath: opts.JournalPath,
		WatchPaths:  opts.WatchPaths,
		Latency:     opts.Latency,
	})
	if err != nil {
		return err
	}
	return d.Run(ctx)
}
