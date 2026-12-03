package signin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/meshploy/packages/client"
)

// A sign-in waits while it is pending, backs off when asked, and collects the
// token once approved; a refusal and an expiry each say so.
func TestWait(t *testing.T) {
	for _, tc := range []struct {
		name   string
		answer []string // the statuses served in turn; "slow" is a 429
		token  string
		err    error
	}{
		{"approved", []string{"pending", "slow", "approved"}, "mcli-x", nil},
		{"denied", []string{"pending", "denied"}, "", ErrDenied},
		{"collected", []string{"collected"}, "", ErrExpired},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var n atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/v1/cli/logins/token" {
					http.NotFound(w, r)
					return
				}
				i := int(n.Add(1)) - 1
				st := tc.answer[min(i, len(tc.answer)-1)]
				if st == "slow" {
					w.WriteHeader(http.StatusTooManyRequests)
					return
				}
				out := map[string]string{"status": st}
				if st == "approved" {
					out["token"] = "mcli-x"
				}
				json.NewEncoder(w).Encode(out)
			}))
			defer srv.Close()
			c := client.New(srv.URL, "")
			// One-second polls keep the test short; a 429 adds five.
			login := client.CLILogin{DeviceCode: "d", Interval: 1, ExpiresAt: time.Now().Add(time.Minute)}
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			tok, err := Wait(ctx, c, login)
			if tok != tc.token || !errors.Is(err, tc.err) {
				t.Errorf("got %q %v, want %q %v", tok, err, tc.token, tc.err)
			}
		})
	}
}

func TestWaitStopsWithItsContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := Wait(ctx, client.New("http://127.0.0.1:1", ""), client.CLILogin{Interval: 1})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
}
