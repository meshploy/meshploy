package k3s

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNextMovesOneMinorAtATime(t *testing.T) {
	list := []Release{{K3s: "v1.36.8+k3s1"}, {K3s: "v1.38.1+k3s1"}, {K3s: "v1.37.10+k3s1"}, {K3s: "v1.37.4+k3s1"}}
	for _, c := range []struct {
		name, current string
		patchOnly     bool
		want          string
	}{
		{"a patch", "v1.38.0+k3s1", false, "v1.38.1+k3s1"},
		{"10 is newer than 4", "v1.37.4+k3s1", true, "v1.37.10+k3s1"},
		{"the next minor", "v1.37.4+k3s1", false, "v1.38.1+k3s1"},
		{"never two minors", "v1.36.8+k3s1", false, "v1.37.10+k3s1"},
		{"by itself, no other minor", "v1.36.8+k3s1", true, ""},
		{"nothing validated within reach", "v1.34.1+k3s1", false, ""},
		{"never back", "v1.38.2+k3s1", false, ""},
		{"a rebuilt release", "v1.38.1+k3s0", false, "v1.38.1+k3s1"},
		{"a release it cannot read", "unknown", false, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := ""
			if r := Next(list, c.current, c.patchOnly, "0.33.0"); r != nil {
				got = r.K3s
			}
			assert.Equal(t, c.want, got)
		})
	}
}

func TestNextIsOneThisMeshployCanTake(t *testing.T) {
	list := []Release{{K3s: "v1.38.1+k3s1", MinMeshploy: "0.40.0"}, {K3s: "v1.37.4+k3s1", MinMeshploy: "0.32.0"}}
	assert.Equal(t, "v1.37.4+k3s1", Next(list, "v1.37.3+k3s1", false, "0.33.0").K3s, "the patch, while the minor waits for Meshploy")
	assert.Equal(t, "v1.38.1+k3s1", Next(list, "v1.37.4+k3s1", false, "0.33.0").K3s, "said when it is all there is")
	assert.Equal(t, "v1.38.1+k3s1", Next(list, "v1.37.3+k3s1", false, "0.40.0").K3s)
}

func TestThePublishedListIsUsable(t *testing.T) {
	b, err := os.ReadFile("../../../../deploy/k3s/versions.json")
	require.NoError(t, err)
	list, err := ParseReleases(b)
	require.NoError(t, err)
	require.NotEmpty(t, list)
	for _, r := range list {
		assert.NotEmpty(t, r.MinMeshploy, r.K3s)
		assert.Len(t, r.SHA256["amd64"], 64, r.K3s)
		assert.Len(t, r.SHA256["arm64"], 64, r.K3s)
	}
	_, err = ParseReleases([]byte(`[{"k3s":"v1.37.4; rm -rf /"}]`))
	assert.Error(t, err)
}

func TestOutOfReach(t *testing.T) {
	list := []Release{{K3s: "v1.38.1+k3s1"}, {K3s: "v1.37.4+k3s1"}, {K3s: "v1.37.3+k3s1"}}
	for current, want := range map[string]string{
		"v1.35.2+k3s1": "v1.37.3+k3s1", "v1.36.8+k3s1": "", "v1.37.4+k3s1": "", "v1.38.1+k3s1": "", "v1.40.0+k3s1": "", "unknown": "",
	} {
		assert.Equal(t, want, OutOfReach(list, current), current)
	}
}
