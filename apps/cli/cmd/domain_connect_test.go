package cmd

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/meshploy/apps/cli/internal/edgeconfig"
	"github.com/meshploy/packages/hostagent"
	"github.com/meshploy/packages/hostagent/dnsprovider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// installDNS is a provider holding one zone, example.com, in memory. broken
// makes it fail the write of that name.
type installDNS struct {
	records []dnsprovider.Record
	broken  string
}

func (m *installDNS) Zones(context.Context) ([]dnsprovider.Zone, error) {
	return []dnsprovider.Zone{{ID: "z1", Name: "example.com"}}, nil
}

func (m *installDNS) Records(_ context.Context, _ dnsprovider.Zone, name string) ([]dnsprovider.Record, error) {
	var out []dnsprovider.Record
	for _, r := range m.records {
		if r.Name == name {
			out = append(out, r)
		}
	}
	return out, nil
}

func (m *installDNS) CreateRecord(_ context.Context, _ dnsprovider.Zone, r dnsprovider.Record) (dnsprovider.Record, error) {
	if r.Name == m.broken {
		return r, errors.New("the provider is away, and quotes cf-token")
	}
	r.ID = uuid.NewString()
	m.records = append(m.records, r)
	return r, nil
}

func (m *installDNS) DeleteRecord(_ context.Context, _ dnsprovider.Zone, id string) error {
	var kept []dnsprovider.Record
	for _, r := range m.records {
		if r.ID != id {
			kept = append(kept, r)
		}
	}
	m.records = kept
	return nil
}

const onDemandEnv = "DOMAIN=mesh.example.com\nDNS_MODE=ondemand\nPUBLIC_IP=203.0.113.10\nMESH_IP=100.64.0.1\n"

func connectServer(t *testing.T) (string, *installDNS) {
	t.Helper()
	inst, _, _ := domainTestServer(t, onDemandEnv)
	dns, orig := &installDNS{}, openDNSProvider
	openDNSProvider = func(_ dnsprovider.Kind, token string) (dnsprovider.Provider, error) {
		if token != "cf-token" {
			return nil, dnsprovider.ErrRejected
		}
		return dns, nil
	}
	t.Cleanup(func() { openDNSProvider = orig })
	return inst, dns
}

func connect(token string, o dnsConnectOptions) (string, error) {
	var out bytes.Buffer
	if o.domain == "" {
		o.domain = "mesh.example.com"
	}
	o.publicIP = "203.0.113.10"
	err := runDomainConnect(context.Background(), strings.NewReader(token), &out, o)
	return out.String(), err
}

// The whole of an install through Cloudflare: a check that changes nothing,
// the records, then an edge that gets its wildcard through the token.
func TestConnectingDNSWhileInstalling(t *testing.T) {
	inst, dns := connectServer(t)

	_, err := connect("cf-token\n", dnsConnectOptions{check: true})
	require.NoError(t, err)
	assert.Empty(t, dns.records, "a check leaves nothing behind")
	assert.NoFileExists(t, filepath.Join(hostDir, hostagent.DNSSetupFile))

	out, err := connect("cf-token", dnsConnectOptions{})
	require.NoError(t, err)
	assert.NotContains(t, out, "cf-token")
	require.Len(t, dns.records, 2, "the wildcard and the domain itself")
	setup, err := hostagent.ReadDNSSetup(hostDir, "mesh.example.com")
	require.NoError(t, err)
	require.NotNil(t, setup)
	for _, r := range dns.records {
		assert.Equal(t, hostagent.DNSRecordComment(setup.DomainID), r.Comment)
	}
	info, err := os.Stat(filepath.Join(hostDir, hostagent.DNSSetupFile))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	_, err = dnsProviderConnected("mesh.example.com")
	require.Error(t, err, "nothing is served yet")
	domainApplyFromEnv, domainApplyNoReload = true, true
	require.NoError(t, runDomainApply(&bytes.Buffer{}))
	id, err := dnsProviderConnected("mesh.example.com")
	require.NoError(t, err)
	assert.Equal(t, setup.ProviderID, id)
	caddyfile, err := os.ReadFile(filepath.Join(inst, "caddy/Caddyfile"))
	require.NoError(t, err)
	assert.Contains(t, string(caddyfile), "dns cloudflare {file./etc/caddy/secrets/"+setup.ProviderID+"}")
	assert.NotContains(t, string(caddyfile), "cf-token")
	secret, err := os.ReadFile(filepath.Join(inst, edgeconfig.SecretsDir, setup.ProviderID))
	require.NoError(t, err)
	assert.Equal(t, "cf-token", string(secret))
	assert.FileExists(t, filepath.Join(hostDir, hostagent.DNSSetupFile), "kept until the API has it")

	// Run again before anyone registered: the same IDs, nothing written twice.
	_, err = connect("cf-token", dnsConnectOptions{})
	require.NoError(t, err)
	assert.Len(t, dns.records, 2)
	again, err := hostagent.ReadDNSSetup(hostDir, "mesh.example.com")
	require.NoError(t, err)
	assert.Equal(t, setup, again)

	// And once the API took the file, a re-run keeps what is served.
	require.NoError(t, hostagent.RemoveDNSSetup(hostDir))
	require.NoError(t, runDomainApply(&bytes.Buffer{}))
	id, err = dnsProviderConnected("mesh.example.com")
	require.NoError(t, err)
	assert.Equal(t, setup.ProviderID, id)

	// Connected anew after the database was wiped: a new provider replaces the
	// one still served.
	_, err = connect("cf-token", dnsConnectOptions{})
	require.NoError(t, err)
	require.NoError(t, runDomainApply(&bytes.Buffer{}))
	id, err = dnsProviderConnected("mesh.example.com")
	require.NoError(t, err)
	assert.NotEqual(t, setup.ProviderID, id)
	assert.FileExists(t, filepath.Join(inst, edgeconfig.SecretsDir, id))
	assert.Len(t, dns.records, 2, "the records already point here")
}

// Before anyone registered, the install can still be arranged another way: the
// provider is dropped, and its token does not wait for an API that will not
// ask for it.
func TestAnInstallChangedAwayFromTheProviderDropsIt(t *testing.T) {
	inst, _ := connectServer(t)
	_, err := connect("cf-token", dnsConnectOptions{})
	require.NoError(t, err)
	domainApplyFromEnv, domainApplyNoReload = true, true
	require.NoError(t, runDomainApply(&bytes.Buffer{}))

	require.NoError(t, os.WriteFile(filepath.Join(inst, ".env"), []byte(strings.Replace(onDemandEnv, "ondemand", "delegation", 1)), 0o600))
	require.NoError(t, runDomainApply(&bytes.Buffer{}))
	_, err = dnsProviderConnected("mesh.example.com")
	assert.ErrorIs(t, err, errNotConnected)
	assert.NoFileExists(t, filepath.Join(hostDir, hostagent.DNSSetupFile))
}

// What stops a connection is said, without the token, and leaves no record and
// no file: the install goes on with records added by hand.
func TestConnectingDNSSaysWhatIsWrong(t *testing.T) {
	_, dns := connectServer(t)

	_, err := connect("", dnsConnectOptions{})
	assert.ErrorContains(t, err, "no token")
	_, err = connect("wrong", dnsConnectOptions{check: true})
	assert.ErrorContains(t, err, "rejected the token")
	_, err = connect("cf-token", dnsConnectOptions{check: true, domain: "mesh.example.org"})
	assert.ErrorContains(t, err, "it can edit example.com")

	dns.records = []dnsprovider.Record{{ID: "op", Type: "CNAME", Name: "*.mesh.example.com", Content: "elsewhere.net"}}
	_, err = connect("cf-token", dnsConnectOptions{check: true})
	assert.ErrorContains(t, err, "elsewhere.net", "found before anything is confirmed")

	dns.records, dns.broken = nil, "mesh.example.com"
	_, err = connect("cf-token", dnsConnectOptions{})
	require.ErrorContains(t, err, "the provider is away")
	assert.NotContains(t, err.Error(), "cf-token")
	assert.Empty(t, dns.records, "the wildcard already written is taken back")
	assert.NoFileExists(t, filepath.Join(hostDir, hostagent.DNSSetupFile))
}
