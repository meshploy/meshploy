package discover

import (
	"context"
	"os"
	"testing"
	"time"
)

// Listens on the real network for a local install, when one is there to
// hear: MESHPLOY_DISCOVER_LIVE=<console URL it should announce>.
func TestBrowseLive(t *testing.T) {
	want := os.Getenv("MESHPLOY_DISCOVER_LIVE")
	if want == "" {
		t.Skip("MESHPLOY_DISCOVER_LIVE is not set")
	}
	found, err := Browse(context.Background(), 4*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range found {
		t.Logf("heard %+v", f)
		if f.ConsoleURL == want && f.CAFingerprint != "" {
			return
		}
	}
	t.Errorf("no announcement for %s among %d heard", want, len(found))
}
