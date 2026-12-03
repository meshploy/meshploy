package handler

import (
	"testing"
	"time"
)

func TestParseShareFor(t *testing.T) {
	for in, want := range map[string]time.Duration{"": 0, "30m": 30 * time.Minute, "8h": 8 * time.Hour, "7d": 7 * 24 * time.Hour, "1.5d": 36 * time.Hour} {
		if got, err := parseShareFor(in); err != nil || got != want {
			t.Errorf("%q: %v %v, want %v", in, got, err, want)
		}
	}
	for _, bad := range []string{"soon", "7days", "d"} {
		if _, err := parseShareFor(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
