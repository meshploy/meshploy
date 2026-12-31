package templates

import "testing"

func TestAnAdvisoryKnowsWhichImagesHaveTheHole(t *testing.T) {
	drupal := Advisory{Images: []string{"drupal"}, Fixed: []string{"10.6.24", "11.4.15", "11.5.1", "12.0.1"}}
	n8n := Advisory{Images: []string{"n8nio/n8n", "docker.n8n.io/n8nio/n8n"}, Fixed: []string{"1.123.112", "2.50.19", "3.7.5", "3.8.1"}}
	umami := Advisory{Images: []string{"ghcr.io/umami-software/umami"}, Fixed: []string{"3.4.1"}}
	verdaccio := Advisory{Images: []string{"verdaccio/verdaccio"}, Fixed: []string{"6.11.6"}, Since: "6.7.3"}
	pgadmin := Advisory{Images: []string{"dpage/pgadmin4"}, Fixed: []string{"9.15"}}
	for _, c := range []struct {
		a           Advisory
		image, safe string // safe "": not affected, or not known
	}{
		{drupal, "drupal:11.4.14-php8.4-apache", "11.4.15"},
		{drupal, "docker.io/library/drupal:11.4.14", "11.4.15"},
		{drupal, "drupal:11.4.15-php8.4-apache", ""},
		{drupal, "drupal:11.4.20", ""},
		{drupal, "drupal:11.3.9", "11.4.15"},
		{drupal, "drupal:11.5.0", "11.5.1"},
		{drupal, "drupal:10.6.24", ""},
		{drupal, "drupal:9.5.0", "10.6.24"},
		{drupal, "drupal:12.0.0", "12.0.1"},
		{drupal, "drupal:12.1.0", ""},
		{drupal, "drupal:13.0.0", ""},
		{drupal, "drupal:php8.4-apache", ""},
		{drupal, "drupal:latest", ""},
		{drupal, "drupal:11.4-apache", ""},
		{drupal, "drupal", ""},
		{drupal, "example.com/drupal:11.4.14", ""},
		{n8n, "docker.n8n.io/n8nio/n8n:2.38.1", "2.50.19"},
		{n8n, "n8nio/n8n:1.124.0", ""},
		{n8n, "n8nio/n8n:3.7.6", ""},
		{n8n, "n8nio/n8n:3.6.0", "3.7.5"},
		{umami, "ghcr.io/umami-software/umami:postgresql-v2.19.0", "3.4.1"},
		{umami, "ghcr.io/umami-software/umami:3.4.0@sha256:abc", "3.4.1"},
		{umami, "ghcr.io/umami-software/umami:3.5.1", ""},
		{verdaccio, "verdaccio/verdaccio:6.7.2", ""},
		{verdaccio, "verdaccio/verdaccio:6.10.1", "6.11.6"},
		{pgadmin, "dpage/pgadmin4:9.9", "9.15"},
		{pgadmin, "dpage/pgadmin4:9.20", ""},
		{pgadmin, "localhost:5000/dpage/pgadmin4", ""},
	} {
		_, safe, yes := c.a.Affects(c.image)
		if safe != c.safe || yes != (c.safe != "") {
			t.Errorf("%s: %q %v, want %q", c.image, safe, yes, c.safe)
		}
	}
}

// A reader that must not wait gets the pinned templates at once when GitHub
// cannot be reached, with no request made.
func TestKnownNeverFetches(t *testing.T) {
	c := NewRemoteCatalog("nobody/nothing", "main", 0, NewEmbeddedCatalog())
	ms, err := c.Known()
	if err != nil || len(ms) == 0 {
		t.Fatalf("%d templates, %v", len(ms), err)
	}
	if !c.lastAttempt.IsZero() {
		t.Error("it went to fetch")
	}
}
