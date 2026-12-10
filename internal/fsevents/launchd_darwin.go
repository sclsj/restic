//go:build darwin

package fsevents

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// LaunchdConfig controls installing/uninstalling restic fseventsd as a macOS launchd service.
type LaunchdConfig struct {
	Label       string
	BinaryPath  string
	SocketPath  string
	JournalPath string
	WatchPaths  []string
	SystemWide  bool // true => /Library/LaunchDaemons (root); false => ~/Library/LaunchAgents
}

// DefaultUserSocketPath returns a writable per-user socket path when running without root.
func DefaultUserSocketPath() string {
	if os.Geteuid() == 0 {
		return DefaultSocketPath
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, "Library", "Caches", "restic", "fseventsd.sock")
	}
	return filepath.Join(os.TempDir(), "restic-fseventsd.sock")
}

// DefaultUserJournalPath returns a writable per-user WAL journal path when running without root.
func DefaultUserJournalPath() string {
	if os.Geteuid() == 0 {
		return DefaultJournalPath
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, "Library", "Caches", "restic", "fsevents.wal")
	}
	return filepath.Join(os.TempDir(), "restic-fsevents.wal")
}

func (cfg LaunchdConfig) plistPath() (string, string, error) {
	label := cfg.Label
	if label == "" {
		label = DefaultLaunchdLabel
	}
	if cfg.SystemWide || os.Geteuid() == 0 {
		return filepath.Join("/Library/LaunchDaemons", label+".plist"), "system", nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", "", err
	}
	domain := fmt.Sprintf("gui/%d", os.Getuid())
	return filepath.Join(home, "Library", "LaunchAgents", label+".plist"), domain, nil
}

// RenderLaunchdPlist builds a valid macOS launchd plist with KeepAlive=true and RunAtLoad=true
// so restic fseventsd survives crashes and system reboots automatically.
func RenderLaunchdPlist(cfg LaunchdConfig) string {
	label := cfg.Label
	if label == "" {
		label = DefaultLaunchdLabel
	}
	bin := cfg.BinaryPath
	if bin == "" {
		if exe, err := os.Executable(); err == nil {
			bin = exe
		} else {
			bin = "/usr/local/bin/restic-macos"
		}
	}
	sock := cfg.SocketPath
	if sock == "" {
		sock = DefaultUserSocketPath()
	}
	journal := cfg.JournalPath
	if journal == "" {
		journal = DefaultUserJournalPath()
	}
	watch := cfg.WatchPaths
	if len(watch) == 0 {
		if home, err := os.UserHomeDir(); err == nil && os.Geteuid() != 0 {
			watch = []string{home}
		} else {
			watch = []string{"/System/Volumes/Data/Users"}
		}
	}

	var args strings.Builder
	writeArg := func(a string) {
		args.WriteString("    <string>")
		args.WriteString(xmlEscape(a))
		args.WriteString("</string>\n")
	}
	writeArg(bin)
	writeArg("fseventsd")
	writeArg("--socket")
	writeArg(sock)
	writeArg("--journal")
	writeArg(journal)
	for _, w := range watch {
		writeArg("--watch")
		writeArg(w)
	}

	logDir := filepath.Dir(journal)
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>%s</string>
  <key>ProgramArguments</key>
  <array>
%s  </array>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <true/>
  <key>ThrottleInterval</key>
  <integer>5</integer>
  <key>ProcessType</key>
  <string>Background</string>
  <key>StandardOutPath</key>
  <string>%s</string>
  <key>StandardErrorPath</key>
  <string>%s</string>
</dict>
</plist>
`, xmlEscape(label), args.String(), xmlEscape(filepath.Join(logDir, "fseventsd.log")), xmlEscape(filepath.Join(logDir, "fseventsd.err.log")))
}

func xmlEscape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&apos;")
	return r.Replace(s)
}

// InstallLaunchdService writes the launchd plist and registers it with launchctl.
func InstallLaunchdService(cfg LaunchdConfig) (string, error) {
	plistPath, domain, err := cfg.plistPath()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(plistPath), 0755); err != nil {
		return "", fmt.Errorf("fsevents: mkdir launchd dir: %w", err)
	}
	if err := os.WriteFile(plistPath, []byte(RenderLaunchdPlist(cfg)), 0644); err != nil {
		return "", fmt.Errorf("fsevents: write plist %s: %w", plistPath, err)
	}

	// Best-effort bootout of any prior version before bootstrapping the updated plist.
	label := cfg.Label
	if label == "" {
		label = DefaultLaunchdLabel
	}
	_ = exec.Command("/bin/launchctl", "bootout", domain+"/"+label).Run()

	if out, err := exec.Command("/bin/launchctl", "bootstrap", domain, plistPath).CombinedOutput(); err != nil {
		// Fallback to legacy `launchctl load -w` for headless/non-GUI macOS 12 sessions.
		if out2, err2 := exec.Command("/bin/launchctl", "load", "-w", plistPath).CombinedOutput(); err2 != nil {
			return plistPath, fmt.Errorf("fsevents: launchctl bootstrap failed (%v: %s); load fallback failed (%v: %s)",
				err, strings.TrimSpace(string(out)), err2, strings.TrimSpace(string(out2)))
		}
	}
	return plistPath, nil
}

// UninstallLaunchdService unloads and removes the launchd plist.
func UninstallLaunchdService(cfg LaunchdConfig) (string, error) {
	plistPath, domain, err := cfg.plistPath()
	if err != nil {
		return "", err
	}
	label := cfg.Label
	if label == "" {
		label = DefaultLaunchdLabel
	}
	_ = exec.Command("/bin/launchctl", "bootout", domain+"/"+label).Run()
	_ = exec.Command("/bin/launchctl", "unload", "-w", plistPath).Run()
	if err := os.Remove(plistPath); err != nil && !os.IsNotExist(err) {
		return plistPath, err
	}
	return plistPath, nil
}

// LaunchdPlistInstalled checks whether the launchd plist exists on disk.
func LaunchdPlistInstalled(cfg LaunchdConfig) (string, bool) {
	p, _, err := cfg.plistPath()
	if err != nil {
		return "", false
	}
	_, statErr := os.Stat(p)
	return p, statErr == nil
}

// EnsureDaemonRunning checks if restic fseventsd is listening on socketPath; if not,
// it auto-launches a detached background `restic fseventsd` process so future incremental
// backups receive live fine-grained file events.
func EnsureDaemonRunning(ctx context.Context, socketPath, journalPath string, watchPaths []string) (bool, error) {
	if socketPath == "" {
		socketPath = DefaultUserSocketPath()
	}
	if journalPath == "" {
		journalPath = DefaultUserJournalPath()
	}

	client := NewClient(socketPath)
	if _, err := client.Status(ctx); err == nil {
		return false, nil // already running
	}

	exe, err := os.Executable()
	if err != nil {
		return false, fmt.Errorf("fsevents: resolve executable for autostart: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(socketPath), 0700); err != nil {
		return false, err
	}
	if err := os.MkdirAll(filepath.Dir(journalPath), 0700); err != nil {
		return false, err
	}

	args := []string{"fseventsd", "--socket", socketPath, "--journal", journalPath}
	for _, w := range watchPaths {
		if w != "" {
			args = append(args, "--watch", w)
		}
	}

	cmd := exec.Command(exe, args...)
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return false, fmt.Errorf("fsevents: autostart daemon failed: %w", err)
	}
	_ = cmd.Process.Release()

	// Wait briefly for the newly launched daemon socket to accept connections.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := client.Status(ctx); err == nil {
			return true, nil
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	return true, nil
}
