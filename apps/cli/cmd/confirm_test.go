package cmd

import (
	"bufio"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/meshploy/packages/client"
)

// A code is asked of someone who uses two-factor, and a password of anyone else.
func TestConfirmSendsTheCodeOrThePassword(t *testing.T) {
	for _, twoFactor := range []bool{true, false} {
		var sent map[string]string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == "GET" {
				_ = json.NewEncoder(w).Encode(map[string]any{"id": "u", "totp_enabled": twoFactor})
				return
			}
			_ = json.NewDecoder(r.Body).Decode(&sent)
			w.WriteHeader(http.StatusNoContent)
		}))
		t.Cleanup(srv.Close)
		if err := confirmItsYou(client.New(srv.URL, "t"), bufio.NewScanner(strings.NewReader("123456\n"))); err != nil {
			t.Fatal(err)
		}
		if (sent["code"] == "123456") != twoFactor || (sent["password"] == "123456") == twoFactor {
			t.Errorf("two-factor %v sent %v", twoFactor, sent)
		}
	}
}
