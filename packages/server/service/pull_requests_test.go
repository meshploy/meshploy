package service

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/meshploy/packages/db"
)

// The list is every page of the open pull requests or an error, and a pull
// request whose commits are not in the repository is a fork's.
func TestOpenPullRequestsAreAllOfThem(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pull := func(n int, head string) string {
		return fmt.Sprintf(`{"number":%d,"title":"t","html_url":"u","updated_at":"2026-12-26T10:00:00Z","head":{"ref":"b","sha":"c%d","repo":%s},"base":{"repo":{"id":7}}}`, n, n, head)
	}
	failSecond := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/app/installations/42/access_tokens":
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"token":"tok"}`)
		case r.URL.Path != "/repos/acme/shop/pulls" || r.Header.Get("Authorization") != "Bearer tok" || r.URL.Query().Get("state") != "open":
			w.WriteHeader(http.StatusNotFound)
		case r.URL.Query().Get("page") == "1":
			var page []string
			for n := 1; n <= 100; n++ {
				page = append(page, pull(n, `{"id":7}`))
			}
			fmt.Fprint(w, "["+strings.Join(page, ",")+"]")
		case failSecond:
			w.WriteHeader(http.StatusBadGateway)
		default:
			fmt.Fprint(w, "["+pull(101, `{"id":8}`)+","+pull(102, "null")+"]")
		}
	}))
	defer srv.Close()
	defer func(was string) { gitHubAPI = was }(gitHubAPI)
	gitHubAPI = srv.URL

	gi := &db.GitIntegration{Provider: "github", GHAppID: "1", InstallationID: "42",
		GHPrivateKey: db.EncryptedString(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))}
	s := &GitIntegrationService{}
	pulls, err := s.openPullRequests(context.Background(), gi, "acme/shop")
	if err != nil || len(pulls) != 102 {
		t.Fatalf("%d pull requests, %v", len(pulls), err)
	}
	if pulls[0].Fork || pulls[0].Commit != "c1" || pulls[0].Branch != "b" || pulls[0].UpdatedAt.IsZero() {
		t.Fatalf("%+v", pulls[0])
	}
	if !pulls[100].Fork || !pulls[101].Fork {
		t.Fatal("a fork's, and a deleted fork's, are forks")
	}
	failSecond = true
	if pulls, err := s.openPullRequests(context.Background(), gi, "acme/shop"); err == nil {
		t.Fatalf("a page that failed is an error, not %d pull requests", len(pulls))
	}
}

func TestNamesAddress(t *testing.T) {
	for text, want := range map[string]bool{
		"postgres://u:p@pg.shop:5432/x": true,
		"HOST=pg.shop":                  true,
		"pg.shop.svc.cluster.local":     true,
		"my-pg.shop:5432":               false,
		"pg.shop-staging.svc":           false,
		"my-pg.shop and pg.shop":        true,
		"":                              false,
	} {
		if got := namesAddress(text, "pg.shop"); got != want {
			t.Errorf("%q: %v", text, got)
		}
	}
	if !namesAddress("100.64.0.1:30432/x", ":30432") || namesAddress("h:304321", ":30432") {
		t.Error("a port is matched whole")
	}
}
