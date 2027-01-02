package discover

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/grandcat/zeroconf"
)

// Announces an install on the real network and asks for it the way Windows
// does: MESHPLOY_DISCOVER_ASK=1.
func TestAskLive(t *testing.T) {
	if os.Getenv("MESHPLOY_DISCOVER_ASK") == "" {
		t.Skip("MESHPLOY_DISCOVER_ASK is not set")
	}
	srv, err := zeroconf.Register("Meshploy on test", Service, "local.", 443,
		[]string{"console=https://192.0.2.1", "ca=sha256:ab"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Shutdown()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	found, err := ask(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range found {
		if f.ConsoleURL == "https://192.0.2.1" && f.Name == "Meshploy on test" {
			t.Logf("heard %+v", f)
			return
		}
	}
	t.Errorf("not heard among %+v", found)
}
