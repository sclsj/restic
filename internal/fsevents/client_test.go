package fsevents

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"testing"
)

func TestClientUnixSocketQueryAndCommit(t *testing.T) {
	// macOS sockaddr_un.sun_path is limited to 104 bytes; use a short /tmp dir.
	dir, err := os.MkdirTemp("/tmp", "rfse-*")
	if err != nil {
		t.Fatalf("os.MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	sockPath := filepath.Join(dir, "s.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("net.Listen unix: %v", err)
	}
	defer ln.Close()

	var committed uint64
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			var req IPCRequest
			if err := json.NewDecoder(conn).Decode(&req); err == nil {
				var resp IPCResponse
				switch req.Op {
				case "query":
					resp = IPCResponse{
						CurrentEventID: 9001,
						DirtyPaths: []DirtyEntry{
							{Path: "/Users/alice/Documents/report.pdf", Cloned: true, Flags: 0x00400000},
						},
					}
				case "commit":
					committed = req.CommitEventID
					resp = IPCResponse{CurrentEventID: committed}
				}
				_ = json.NewEncoder(conn).Encode(resp)
			}
			_ = conn.Close()
		}
	}()

	client := NewClient(sockPath)
	resp, err := client.QueryDirtyPaths(context.Background(), 100)
	if err != nil {
		t.Fatalf("QueryDirtyPaths: %v", err)
	}
	if resp.CurrentEventID != 9001 || len(resp.DirtyPaths) != 1 || !resp.DirtyPaths[0].Cloned {
		t.Fatalf("unexpected query response: %+v", resp)
	}

	if err := client.CommitCursor(context.Background(), resp.CurrentEventID); err != nil {
		t.Fatalf("CommitCursor: %v", err)
	}
	if committed != 9001 {
		t.Fatalf("expected committed cursor 9001, got %d", committed)
	}
}
