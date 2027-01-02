package join

import (
	"os"
	"regexp"
	"runtime"
	"strings"
)

var (
	nameUnsafe = regexp.MustCompile(`[^a-z0-9-]`)
	nameRuns   = regexp.MustCompile(`-+`)
)

// ThisNode is the name this computer, called hostname, joins as. Windows has a
// short name beside the full one, 15 characters at most, which is the one its
// script uses.
func ThisNode(hostname string) string {
	if short := os.Getenv("COMPUTERNAME"); runtime.GOOS == "windows" && short != "" {
		hostname = short
	}
	return NodeName(runtime.GOOS, hostname)
}

// NodeName is the name the join scripts give a machine on goos called
// hostname, which is how a space lists it: the API matches it exactly. It
// follows deploy/install.sh and deploy/join's scripts.
func NodeName(goos, hostname string) string {
	name := strings.ToLower(hostname)
	if goos != "windows" {
		// hostname -s on Linux; a Mac's hostname ends in .local.
		name, _, _ = strings.Cut(name, ".")
	}
	if goos == "linux" {
		return strings.ReplaceAll(name, "_", "-")
	}
	name = strings.Trim(nameRuns.ReplaceAllString(nameUnsafe.ReplaceAllString(name, "-"), "-"), "-")
	switch {
	case name != "":
		return name
	case goos == "darwin":
		return "mac"
	}
	return goos
}
