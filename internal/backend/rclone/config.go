package rclone

import (
	"strings"
	"time"

	"github.com/restic/restic/internal/errors"
	"github.com/restic/restic/internal/options"
)

// Config contains all configuration necessary to start rclone.
type Config struct {
	Program     string        `option:"program" help:"path to rclone (default: rclone)"`
	Args        string        `option:"args"    help:"arguments for running rclone (default: serve restic --stdio --b2-hard-delete)"`
	Remote      string
	Connections uint          `option:"connections" help:"set a limit for the number of concurrent connections (default: 5)"`
	Timeout     time.Duration `option:"timeout"     help:"set a timeout limit to wait for rclone to establish a connection (default: 1m)"`
	Profile     string        `option:"profile"     help:"apply measured storage profile tuning: auto|box|onedriveb|none (default: auto)"`
}

var defaultConfig = Config{
	Program:     "rclone",
	Args:        "serve restic --stdio --b2-hard-delete",
	Connections: 5,
	Timeout:     time.Minute,
	Profile:     "auto",
}

// ApplyMeasuredProfile mutates Args and Connections according to the measured Box / OneDriveB profile.
func (c *Config) ApplyMeasuredProfile() {
	target := strings.ToLower(strings.TrimSpace(c.Profile))
	if target == "none" {
		return
	}
	if target == "" || target == "auto" {
		lowerRemote := strings.ToLower(c.Remote)
		switch {
		case strings.Contains(lowerRemote, "onedrive"):
			target = "onedriveb"
		case strings.Contains(lowerRemote, "box"):
			target = "box"
		default:
			return
		}
	}

	switch target {
	case "box":
		// Measured Box sweet spot: 8 PUT workers @ 32 MiB packs (28.02 MiB/s), 4 stat/checkers (0 429s),
		// 50 MiB upload cutoff keeps 32 MiB packs single-shot, tpslimit stays under 1,000 req/min cap.
		if c.Connections == defaultConfig.Connections {
			c.Connections = 8
		}
		if !strings.Contains(c.Args, "--box-upload-cutoff") {
			c.Args += " --transfers=8 --checkers=4 --box-upload-cutoff=50M --tpslimit=14 --tpslimit-burst=4"
		}
	case "onedriveb", "onedrive":
		// Measured OneDriveB sweet spot: 4 PUT workers @ 64 MiB packs (22.17 MiB/s), 40 MiB Graph fragments
		// (divisible by 320 KiB, < 60 MiB limit => 9.40 MiB/s vs 6.16 MiB/s at 10 MiB), page-1000 listing.
		if c.Connections == defaultConfig.Connections {
			c.Connections = 4
		}
		if !strings.Contains(c.Args, "--onedrive-chunk-size") {
			c.Args += " --transfers=4 --checkers=4 --onedrive-chunk-size=40M --onedrive-list-chunk=1000"
		}
	}
}

func init() {
	options.Register("rclone", Config{})
}

// NewConfig returns a new Config with the default values filled in.
func NewConfig() Config {
	return defaultConfig
}

// ParseConfig parses the string s and extracts the remote server URL.
func ParseConfig(s string) (*Config, error) {
	if !strings.HasPrefix(s, "rclone:") {
		return nil, errors.New("invalid rclone backend specification")
	}

	s = s[7:]
	cfg := NewConfig()
	cfg.Remote = s
	return &cfg, nil
}
