package service_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/meshploy/packages/db"
	"github.com/meshploy/packages/hostagent"
	"github.com/meshploy/packages/server/config"
	"github.com/meshploy/packages/server/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An install with no domain: its one domain is local, served on the LAN entry
// the installer recorded, with no public address at all.
func TestPublishEdgeServesALocalInstallOnItsLAN(t *testing.T) {
	gdb := newTestDB(t)
	host := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(host, "inbox"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(host, "state"), 0o755))
	cfg := &config.Config{GatewayIP: "100.64.0.1", HostDir: host, DNSMode: "local",
		LAN: &hostagent.EdgeLAN{IP: "192.168.1.20", Name: "meshbox.local"}}
	svc := service.New(gdb, cfg)
	org := &db.Organization{Name: "home", Slug: "home-" + uuid.NewString()[:8]}
	require.NoError(t, gdb.Create(org).Error)
	ctx := context.Background()

	require.NoError(t, svc.Domains.CreateSeeded(ctx, org.ID, "meshbox.internal", db.DNSModeLocal))
	require.NoError(t, svc.System.PublishEdge(ctx, org.ID, uuid.New()))

	snap := desired(t, host)
	require.Len(t, snap.Domains, 1)
	assert.Equal(t, hostagent.EdgeDNSLocal, snap.Domains[0].DNSMode)
	require.NotNil(t, snap.LAN)
	assert.Equal(t, "192.168.1.20", snap.LAN.IP)
	assert.Equal(t, "meshbox.local", snap.LAN.Name)
	assert.Empty(t, snap.PublicIP)
	assert.True(t, snap.LocalOnly())

	// A local domain is the installer's alone, and keeps its mode.
	_, err := svc.Domains.Create(ctx, org.ID, "other.internal", db.DNSModeLocal)
	require.Error(t, err)
	var d db.Domain
	require.NoError(t, gdb.Where("organization_id = ?", org.ID).First(&d).Error)
	_, err = svc.Domains.SetDNSMode(ctx, d.ID, db.DNSModeOnDemand)
	require.Error(t, err)

	// With no LAN address recorded there is nothing to serve it on.
	cfg.LAN = nil
	require.Error(t, svc.System.PublishEdge(ctx, org.ID, uuid.New()))
}
