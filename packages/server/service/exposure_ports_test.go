package service

import (
	"os"
	"regexp"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The notice names only what every interface serves: a port compose binds to
// the loopback or the mesh address is not one of them.
func TestPublishedPortsLeaveOutWhatComposeBindsToAnAddress(t *testing.T) {
	compose, err := os.ReadFile("../../../deploy/docker-compose.yml")
	require.NoError(t, err)
	for _, p := range publishedPorts() {
		assert.NotRegexp(t, regexp.MustCompile(`- "(127\.0\.0\.1|\$\{MESH_IP[^}]*\}):`+strconv.Itoa(p.Port)+`:`), string(compose), p.Service)
	}
	assert.Regexp(t, regexp.MustCompile(`- "127\.0\.0\.1:5000:`), string(compose), "the registry's line is still found this way")
}
