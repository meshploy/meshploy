package registryguard

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

const digest = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func guarded(t *testing.T) (*Guard, *httptest.Server, *[]*http.Request) {
	t.Helper()
	var seen []*http.Request
	registry := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { seen = append(seen, r) }))
	t.Cleanup(registry.Close)
	u, _ := url.Parse(registry.URL)
	g := New("a secret", u)
	srv := httptest.NewServer(g)
	t.Cleanup(srv.Close)
	return g, srv, &seen
}

func ask(t *testing.T, base, method, path, user, pass string) int {
	t.Helper()
	req, err := http.NewRequest(method, base+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if user != "" {
		req.SetBasicAuth(user, pass)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

func hour() int64 { return time.Now().Add(time.Hour).Unix() }

// A pass opens the image it was made for and the folder it is built from, and
// nothing else, whatever another project's image is called.
func TestAPassOpensOneImage(t *testing.T) {
	g, srv, _ := guarded(t)
	pass := g.Issue(Pass{Repo: "shop-web", Tag: "abc12345", SourceRepo: "shop-web-source", SourceDigest: digest, Expires: hour()})
	for _, c := range []struct {
		method, path string
		want         int
	}{
		{"GET", "/v2/", 200},
		{"POST", "/v2/shop-web/blobs/uploads/", 200},
		{"PATCH", "/v2/shop-web/blobs/uploads/0b1c-2d?_state=x", 200},
		{"PUT", "/v2/shop-web/blobs/uploads/0b1c-2d?digest=" + digest, 200},
		{"HEAD", "/v2/shop-web/blobs/" + digest, 200},
		{"PUT", "/v2/shop-web/manifests/abc12345", 200},
		{"PUT", "/v2/shop-web/manifests/" + digest, 200},
		{"HEAD", "/v2/shop-web/manifests/abc12345", 200},
		{"GET", "/v2/shop-web-source/blobs/" + digest, 200},

		{"GET", "/v2/_catalog", 403},
		{"GET", "/v2/shop-web/tags/list", 403},
		{"PUT", "/v2/shop-web/manifests/ffffffff", 403},
		{"GET", "/v2/shop-web/manifests/ffffffff", 403},
		{"DELETE", "/v2/shop-web/manifests/" + digest, 403},
		{"DELETE", "/v2/shop-web/blobs/" + digest, 403},
		{"PUT", "/v2/shop-web-source/blobs/" + digest, 403},
		{"POST", "/v2/shop-web-source/blobs/uploads/", 403},
		{"PUT", "/v2/bank-web/manifests/abc12345", 403},
		{"POST", "/v2/bank-web/blobs/uploads/", 403},
		{"GET", "/v2/shop-web/../bank-web/manifests/abc12345", 403},
		{"GET", "/v2/shop-web%2F..%2Fbank-web/manifests/abc12345", 403},
		{"PUT", "/v2/shop-web/blobs/uploads/../../../bank-web/manifests/abc12345", 403},
		{"GET", "/api/v1/orgs", 403},
	} {
		if got := ask(t, srv.URL, c.method, c.path, User, pass); got != c.want {
			t.Errorf("%s %s: %d, want %d", c.method, c.path, got, c.want)
		}
	}
}

// No pass, one that was changed, one signed by another install and one that
// has run out all open nothing.
func TestOnlyAPassGivenHereOpensAnything(t *testing.T) {
	g, srv, seen := guarded(t)
	good := Pass{Repo: "shop-web", Tag: "abc12345", Expires: hour()}
	other := New("another secret", &url.URL{})
	old := good
	old.Expires = time.Now().Add(-time.Second).Unix()
	bank := good
	bank.Repo = "bank-web"
	_, sig, _ := strings.Cut(g.Issue(good), ".")
	payload, _, _ := strings.Cut(g.Issue(bank), ".")
	for name, c := range map[string][2]string{
		"none":               {"", ""},
		"empty":              {User, ""},
		"another user":       {"admin", g.Issue(good)},
		"expired":            {User, g.Issue(old)},
		"another install's":  {User, other.Issue(good)},
		"a changed one":      {User, payload + "." + sig},
		"without signature":  {User, payload},
		"an empty signature": {User, payload + "."},
	} {
		if got := ask(t, srv.URL, "PUT", "/v2/shop-web/manifests/abc12345", c[0], c[1]); got != http.StatusUnauthorized {
			t.Errorf("%s: %d, want 401", name, got)
		}
	}
	if len(*seen) != 0 {
		t.Errorf("%d requests reached the registry", len(*seen))
	}
}

// A layer is never taken from another project's repository, and the registry
// is not handed the pass.
func TestALayerIsNotTakenFromAnotherRepository(t *testing.T) {
	g, srv, seen := guarded(t)
	pass := g.Issue(Pass{Repo: "shop-web", Tag: "abc12345", Expires: hour()})
	start := "/v2/shop-web/blobs/uploads/?mount=" + digest
	for _, q := range []string{"&from=bank-web", "&from=shop-web&from=bank-web", "", "&from=shop-web"} {
		if got := ask(t, srv.URL, "POST", start+q, User, pass); got != 200 {
			t.Fatalf("%q: %d", q, got)
		}
	}
	for i, r := range *seen {
		if own := i == 3; r.URL.Query().Has("mount") != own {
			t.Errorf("request %d reached the registry as %s", i, r.URL)
		}
		if r.Header.Get("Authorization") != "" {
			t.Error("the registry was handed the pass")
		}
		if "http://"+r.Host != srv.URL {
			t.Errorf("the registry was asked as %s, so an upload would continue there", r.Host)
		}
	}
}
