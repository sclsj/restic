package fsevents

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"time"
)

const (
	DefaultSocketPath  = "/var/run/restic-fseventsd.sock"
	DefaultJournalPath = "/var/db/restic-fseventsd/events.wal"
)

// DirtyEntry represents a coalesced dirty path reported by restic-fseventsd.
type DirtyEntry struct {
	Path            string `json:"path"`
	MustScanSubDirs bool   `json:"must_scan_subdirs,omitempty"`
	Cloned          bool   `json:"cloned,omitempty"`
	Flags           uint32 `json:"flags"`
}

type IPCRequest struct {
	Op            string `json:"op"` // "query" or "commit"
	SinceEventID  uint64 `json:"since_event_id,omitempty"`
	CommitEventID uint64 `json:"commit_event_id,omitempty"`
}

type IPCResponse struct {
	CurrentEventID   uint64       `json:"current_event_id"`
	FullScanRequired bool         `json:"full_scan_required"`
	DirtyPaths       []DirtyEntry `json:"dirty_paths"`
}

// Client queries the background macOS FSEvents daemon over a local Unix socket.
type Client struct {
	SocketPath string
}

func NewClient(socketPath string) *Client {
	if socketPath == "" {
		socketPath = DefaultSocketPath
	}
	return &Client{SocketPath: socketPath}
}

func (c *Client) roundTrip(ctx context.Context, req IPCRequest) (*IPCResponse, error) {
	dialer := net.Dialer{Timeout: 3 * time.Second}
	conn, err := dialer.DialContext(ctx, "unix", c.SocketPath)
	if err != nil {
		return nil, fmt.Errorf("fsevents: connect %s: %w", c.SocketPath, err)
	}
	defer conn.Close()

	if err := json.NewEncoder(conn).Encode(req); err != nil {
		return nil, err
	}
	var resp IPCResponse
	if err := json.NewDecoder(conn).Decode(&resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// QueryDirtyPaths returns the coalesced list of changed paths since sinceEventID.
func (c *Client) QueryDirtyPaths(ctx context.Context, sinceEventID uint64) (*IPCResponse, error) {
	return c.roundTrip(ctx, IPCRequest{Op: "query", SinceEventID: sinceEventID})
}

// CommitCursor advances the daemon watermark after a backup snapshot commits cleanly.
func (c *Client) CommitCursor(ctx context.Context, eventID uint64) error {
	_, err := c.roundTrip(ctx, IPCRequest{Op: "commit", CommitEventID: eventID})
	return err
}
