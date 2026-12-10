//go:build !darwin

package fsevents

import (
	"context"
	"errors"
)

type LaunchdConfig struct {
	Label       string
	BinaryPath  string
	SocketPath  string
	JournalPath string
	WatchPaths  []string
	SystemWide  bool
}

func DefaultUserSocketPath() string  { return DefaultSocketPath }
func DefaultUserJournalPath() string { return DefaultJournalPath }

func RenderLaunchdPlist(_ LaunchdConfig) string { return "" }

func InstallLaunchdService(_ LaunchdConfig) (string, error) {
	return "", errors.New("launchd service installation is only supported on macOS (darwin)")
}

func UninstallLaunchdService(_ LaunchdConfig) (string, error) {
	return "", errors.New("launchd service removal is only supported on macOS (darwin)")
}

func LaunchdPlistInstalled(_ LaunchdConfig) (string, bool) { return "", false }

func EnsureDaemonRunning(_ context.Context, _, _ string, _ []string) (bool, error) {
	return false, errors.New("fsevents daemon autostart is only supported on macOS (darwin)")
}
