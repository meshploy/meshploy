package templates

import (
	"regexp"
	"strconv"
	"strings"
)

// Advisory is a security hole in a template's app that a newer version closes.
// It is told by the image a service runs, so it goes away once the service has
// moved on, whoever changed it and wherever.
type Advisory struct {
	// Images are the names the app's image goes by, without a tag.
	Images []string `yaml:"images" json:"images"`
	// Fixed is the first safe version of each release line that has one, such
	// as 10.6.24 and 11.4.15.
	Fixed []string `yaml:"fixed" json:"fixed"`
	// Since is the first version with the hole; empty is every one.
	Since string `yaml:"since" json:"since,omitempty"`
	// Severity is critical or high; a lesser hole gets no notice.
	Severity string `yaml:"severity" json:"severity"`
	Summary  string `yaml:"summary"  json:"summary"`
	Link     string `yaml:"link"     json:"link"`
	// Upgrade is what to know before moving, such as a slow migration.
	Upgrade string `yaml:"upgrade" json:"upgrade,omitempty"`
	// TemplateOnly keeps it to apps installed from the template: elsewhere the
	// image's tag may not say what runs, as when the app's own files are in a
	// volume.
	TemplateOnly bool `yaml:"template_only" json:"template_only,omitempty"`
}

// Affects reports whether an image has the hole, the version it is at and the
// nearest safe one. A tag that names no version, such as latest, is not
// guessed at.
func (a Advisory) Affects(image string) (at, safe string, yes bool) {
	name, tag := splitImage(image)
	named := false
	for _, i := range a.Images {
		n, _ := splitImage(i)
		named = named || n == name
	}
	v := tagVersion(tag)
	if !named || v == nil {
		return "", "", false
	}
	if since := tagVersion(a.Since); since != nil && compareVersions(v, since) < 0 {
		return "", "", false
	}
	// Safe is at or past the fix of its own line (the same first two numbers),
	// or past a fix with no later one in the same major version.
	var next, below, above []int
	for _, s := range a.Fixed {
		f := tagVersion(s)
		if f == nil {
			continue
		}
		// A tag such as 6.9 is whichever 6.9 release was pulled: not known.
		if len(v) < len(f) && compareVersions(v, f[:len(v)]) == 0 {
			return "", "", false
		}
		if compareVersions(v, f) >= 0 {
			if sameLine(v, f, 2) {
				return "", "", false
			}
			if below == nil || compareVersions(f, below) > 0 {
				below = f
			}
			continue
		}
		if next == nil || compareVersions(f, next) < 0 {
			next, safe = f, s
		}
		if sameLine(v, f, 1) {
			above = f
		}
	}
	if next == nil || (below != nil && above == nil) {
		return "", "", false
	}
	return joinVersion(v), safe, true
}

// splitImage is an image's name as Docker Hub's short and long forms agree on
// it, and its tag.
func splitImage(image string) (name, tag string) {
	name, _, _ = strings.Cut(strings.TrimSpace(image), "@")
	if i := strings.LastIndexByte(name, ':'); i > strings.LastIndexByte(name, '/') {
		name, tag = name[:i], name[i+1:]
	}
	for _, p := range []string{"docker.io/", "index.docker.io/", "library/"} {
		name = strings.TrimPrefix(name, p)
	}
	return strings.ToLower(name), tag
}

// versionInTag finds the version a tag starts with: 11.4.15-php8.4-apache,
// v2.41.0, postgresql-v2.19.0. php8.4-apache has none.
var versionInTag = regexp.MustCompile(`^(?:[a-z]+-v|v)?([0-9]+(?:\.[0-9]+)+)`)

func tagVersion(tag string) []int {
	m := versionInTag.FindStringSubmatch(tag)
	if m == nil {
		return nil
	}
	var out []int
	for _, p := range strings.Split(m[1], ".") {
		n, err := strconv.Atoi(p)
		if err != nil {
			return nil
		}
		out = append(out, n)
	}
	return out
}

func joinVersion(v []int) string {
	parts := make([]string, len(v))
	for i, n := range v {
		parts[i] = strconv.Itoa(n)
	}
	return strings.Join(parts, ".")
}

func compareVersions(a, b []int) int {
	for i := range max(len(a), len(b)) {
		var x, y int
		if i < len(a) {
			x = a[i]
		}
		if i < len(b) {
			y = b[i]
		}
		if x != y {
			return x - y
		}
	}
	return 0
}

func sameLine(a, b []int, parts int) bool {
	return len(a) >= parts && len(b) >= parts && compareVersions(a[:parts], b[:parts]) == 0
}
