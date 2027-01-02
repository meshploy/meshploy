package update

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestNewer(t *testing.T) {
	tag := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"tag_name":"` + tag + `"}`))
	}))
	defer srv.Close()
	for _, c := range []struct{ latest, have, want string }{
		{"v0.34.0", "0.33.0", "0.34.0"},
		{"v0.10.0", "0.9.9", "0.10.0"},
		{"v1.0.0", "0.33.5", "1.0.0"},
		{"v0.33.0", "0.33.0", ""},
		{"v0.33.0", "0.33.0+abc1234", ""},
		{"v0.33.0", "0.34.0", ""},
		{"v0.34.0", "", ""}, // built by hand
	} {
		tag = c.latest
		got, err := Newer(context.Background(), srv.URL, c.have)
		if err != nil || got != c.want {
			t.Errorf("latest %s, have %q: %q %v, want %q", c.latest, c.have, got, err, c.want)
		}
	}
	tag = "nightly"
	if got, err := Newer(context.Background(), srv.URL, "0.33.0"); err == nil || got != "" {
		t.Errorf("a release with no version gave %q %v", got, err)
	}
}
