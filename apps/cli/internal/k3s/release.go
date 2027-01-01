// Package k3s moves a cluster to another k3s release: the server first, then
// each machine, and all of it back when something goes wrong.
package k3s

import (
	"cmp"
	"encoding/json"
	"fmt"
)

// Release is one k3s release Meshploy has validated (deploy/k3s/versions.json).
type Release struct {
	K3s string `json:"k3s"`
	// MinMeshploy is the oldest Meshploy it was validated with.
	MinMeshploy string `json:"min_meshploy"`
	// SHA256 is the k3s program's, by architecture.
	SHA256 map[string]string `json:"sha256"`
}

// ParseReleases reads the published list, refusing one with an entry it
// cannot use.
func ParseReleases(b []byte) ([]Release, error) {
	var list []Release
	if err := json.Unmarshal(b, &list); err != nil {
		return nil, fmt.Errorf("read the validated k3s releases: %w", err)
	}
	for _, r := range list {
		if _, ok := parse(r.K3s); !ok {
			return nil, fmt.Errorf("read the validated k3s releases: %q is not a k3s release", r.K3s)
		}
	}
	return list, nil
}

type number struct{ major, minor, patch, build int }

func parse(release string) (n number, ok bool) {
	_, err := fmt.Sscanf(release, "v%d.%d.%d+k3s%d", &n.major, &n.minor, &n.patch, &n.build)
	return n, err == nil && release == fmt.Sprintf("v%d.%d.%d+k3s%d", n.major, n.minor, n.patch, n.build)
}

// Compare orders two k3s releases. One that cannot be read is the older.
func Compare(a, b string) int {
	x, _ := parse(a)
	y, _ := parse(b)
	return cmp.Or(cmp.Compare(x.major, y.major), cmp.Compare(x.minor, y.minor),
		cmp.Compare(x.patch, y.patch), cmp.Compare(x.build, y.build))
}

// SameMinor reports whether moving between a and b is a patch. k3s can then go
// back without its database.
func SameMinor(a, b string) bool {
	x, okA := parse(a)
	y, okB := parse(b)
	return okA && okB && x.major == y.major && x.minor == y.minor
}

// Next is the release a server on current moves to: the newest validated patch
// of its own minor when patchOnly, else the newest of its minor or the one
// after. Kubernetes does not support skipping a minor. One this Meshploy is too
// old for comes last: it is the answer only when nothing else fits. Nil when
// there is none.
func Next(list []Release, current string, patchOnly bool, meshploy string) *Release {
	from, ok := parse(current)
	if !ok {
		return nil
	}
	var best *Release
	bestFits := false
	for i, r := range list {
		to, _ := parse(r.K3s)
		step := to.minor - from.minor
		if to.major != from.major || step < 0 || step > 1 || (patchOnly && step != 0) || Compare(r.K3s, current) <= 0 {
			continue
		}
		fits := !OlderMeshploy(meshploy, r.MinMeshploy)
		if best == nil || fits && !bestFits || fits == bestFits && Compare(r.K3s, best.K3s) > 0 {
			best, bestFits = &list[i], fits
		}
	}
	return best
}

// OutOfReach is the oldest validated release newer than current when current is
// too old to move to any, a minor being skipped, and empty otherwise.
func OutOfReach(list []Release, current string) string {
	oldest := ""
	if _, ok := parse(current); !ok || Next(list, current, false, "") != nil {
		return ""
	}
	for _, r := range list {
		if Compare(r.K3s, current) > 0 && (oldest == "" || Compare(r.K3s, oldest) < 0) {
			oldest = r.K3s
		}
	}
	return oldest
}
