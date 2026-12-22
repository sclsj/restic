//go:build darwin && cgo

package fsevents

import (
	"testing"
	"time"
)

func TestWriterHistoryUnixSeconds(t *testing.T) {
	for _, tc := range []struct {
		stamp string
		want  float64
	}{
		{"1969-12-31T23:59:59.75Z", -.25},
		{"1970-01-01T00:00:00Z", 0},
		{"2001-01-01T00:00:00Z", 978307200},
		{"2026-01-01T08:00:00.125+08:00", 1767225600.125},
	} {
		d, err := time.Parse(time.RFC3339Nano, tc.stamp)
		if err != nil {
			t.Fatal(err)
		}
		if got := deviceHistorySeconds(d); got != tc.want {
			t.Errorf("%s got %.9f want %.9f", tc.stamp, got, tc.want)
		}
	}
}
