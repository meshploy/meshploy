package service_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/meshploy/packages/db"
	"github.com/meshploy/packages/hostagent"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The provider given at install becomes the organization's when its domain is
// created, under the IDs the edge and the records already carry, and the edge
// published from the database is the one the install set up.
func TestTheInstallsDNSProviderIsTakenWithItsDomain(t *testing.T) {
	svc, gdb, org, host := edgeServer(t)
	ctx := context.Background()
	setup := hostagent.DNSSetup{
		Domain: "mesh.example.com", DomainID: uuid.NewString(), ProviderID: uuid.NewString(),
		Kind: "cloudflare", Token: "cf-token", Zones: []string{"example.com"},
	}
	require.NoError(t, hostagent.WriteDNSSetup(host, setup))

	require.NoError(t, svc.Domains.SeedFromInstall(ctx, org, "mesh.example.com", db.DNSModeOnDemand, host))
	assert.NoFileExists(t, filepath.Join(host, hostagent.DNSSetupFile), "the token must not wait in the inbox")

	var d db.Domain
	require.NoError(t, gdb.First(&d, "base_domain = ?", "mesh.example.com").Error)
	assert.Equal(t, setup.DomainID, d.ID.String())
	assert.True(t, d.IsPrimary)
	require.NotNil(t, d.DNSProviderID)
	assert.Equal(t, setup.ProviderID, d.DNSProviderID.String())
	p, err := svc.DNSProviders.Get(ctx, org, *d.DNSProviderID)
	require.NoError(t, err)
	assert.Equal(t, "cf-token", string(p.Token))
	assert.Equal(t, []string{"example.com"}, p.Zones)

	var stored string
	require.NoError(t, gdb.Table("dns_providers").Select("token").Where("id = ?", p.ID).Scan(&stored).Error)
	assert.NotContains(t, stored, "cf-token", "encrypted at rest")

	require.NoError(t, svc.System.PublishEdge(ctx, org, uuid.New()))
	snap := desired(t, host)
	require.NotNil(t, snap.Domains[0].DNSProvider)
	assert.Equal(t, setup.ProviderID, snap.Domains[0].DNSProvider.ID)

	// Every start seeds again, and finds it done.
	require.NoError(t, svc.Domains.SeedFromInstall(ctx, org, "mesh.example.com", db.DNSModeOnDemand, host))
}

// With none given, or one for a domain this install no longer has, the domain
// is created as before.
func TestAnInstallWithoutAProviderSeedsAPlainDomain(t *testing.T) {
	svc, gdb, org, host := edgeServer(t)
	require.NoError(t, hostagent.WriteDNSSetup(host, hostagent.DNSSetup{
		Domain: "old.example.com", DomainID: uuid.NewString(), ProviderID: uuid.NewString(), Kind: "cloudflare", Token: "cf-token",
	}))
	require.NoError(t, svc.Domains.SeedFromInstall(context.Background(), org, "mesh.example.com", db.DNSModeOnDemand, host))
	var d db.Domain
	require.NoError(t, gdb.First(&d, "base_domain = ?", "mesh.example.com").Error)
	assert.Nil(t, d.DNSProviderID)
}
