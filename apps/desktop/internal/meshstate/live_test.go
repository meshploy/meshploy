package meshstate

import (
	"context"
	"os"
	"runtime"
	"testing"
)

// TestLiveRead reads this computer's own state: MESHPLOY_MESHSTATE_LIVE=1.
func TestLiveRead(t *testing.T) {
	if os.Getenv("MESHPLOY_MESHSTATE_LIVE") == "" {
		t.Skip("MESHPLOY_MESHSTATE_LIVE is not set")
	}
	st := Read(context.Background(), runtime.GOOS)
	t.Logf("separate=%v mesh=%+v system=%+v", st.Separate, st.Mesh, st.System)
}
