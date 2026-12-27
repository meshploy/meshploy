package service

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/meshploy/packages/db"
)

// The App takes back its own comment by the marker, and never one a person
// wrote the marker in; what GitHub refuses is told apart.
func TestGitHubCommentsAreTheAppsOwn(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	const marker = "<!-- mark -->"
	existing := `[{"id":5,"body":"<!-- mark -->\nmine","performed_via_github_app":null},{"id":6,"body":"<!-- mark -->\nother","performed_via_github_app":{"id":9}}`
	status, answer := 0, ""
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/access_tokens") {
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"token":"tok"}`)
			return
		}
		if r.Method == http.MethodGet {
			fmt.Fprint(w, existing+"]")
			return
		}
		var in struct{ Body string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		calls = append(calls, r.Method+" "+r.URL.Path+" "+in.Body)
		if status != 0 {
			w.WriteHeader(status)
			fmt.Fprint(w, answer)
			return
		}
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		fmt.Fprint(w, `{"id":77,"updated_at":"2026-12-27T10:00:00Z"}`)
	}))
	defer srv.Close()
	defer func(was string) { gitHubAPI = was }(gitHubAPI)
	gitHubAPI = srv.URL

	ctx := context.Background()
	gi := &db.GitIntegration{Provider: "github", GHAppID: "1", InstallationID: "42",
		GHPrivateKey: db.EncryptedString(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))}
	var c gitHubComments
	put := func(id int64) error {
		_, _, err := c.put(ctx, gi, "acme/shop", 12, id, marker, "hello")
		return err
	}
	last := func() string { return calls[len(calls)-1] }

	id, at, err := c.put(ctx, gi, "acme/shop", 12, 0, marker, "hello")
	if err != nil || id != 77 || at.IsZero() || last() != "POST /repos/acme/shop/issues/12/comments hello" {
		t.Fatalf("%d %v %v %s", id, at, err, last())
	}
	existing += `,{"id":8,"body":"<!-- mark -->\nold","performed_via_github_app":{"id":1}}`
	if err := put(0); err != nil || last() != "PATCH /repos/acme/shop/issues/comments/8 hello" {
		t.Fatalf("%v %s", err, last())
	}
	if err := c.remove(ctx, gi, "acme/shop", 12, 8); err != nil || last() != "DELETE /repos/acme/shop/issues/comments/8 " {
		t.Fatalf("%v %s", err, last())
	}

	status = http.StatusNotFound
	if err := put(8); !errors.Is(err, errCommentGone) {
		t.Fatal(err)
	}
	status, answer = http.StatusForbidden, `{"message":"Resource not accessible by integration"}`
	if err := put(8); !errors.As(err, new(commentRefused)) {
		t.Fatal(err)
	}
	answer = `{"message":"API rate limit exceeded"}`
	if err := put(8); err == nil || errors.As(err, new(commentRefused)) {
		t.Fatal(err)
	}
}
