package join

import (
	"context"
	"os"
	"runtime"
	"testing"
)

// TestRunLive joins this machine to the install at MESHPLOY_JOIN_LIVE with
// the token in MESHPLOY_JOIN_TOKEN, asking for administrator rights as the
// app does. With a token the install refuses, it shows what a person would
// read.
func TestRunLive(t *testing.T) {
	api := os.Getenv("MESHPLOY_JOIN_LIVE")
	if api == "" {
		t.Skip("set MESHPLOY_JOIN_LIVE and MESHPLOY_JOIN_TOKEN")
	}
	out, err := Run(context.Background(), Plan{OS: runtime.GOOS, APIURL: api, Token: os.Getenv("MESHPLOY_JOIN_TOKEN")})
	t.Logf("output:\n%s\nerror: %v", out, err)
}
