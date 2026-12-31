package service_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	meshdb "github.com/meshploy/packages/db"
	"github.com/meshploy/packages/server/service"
	"github.com/meshploy/packages/server/templates"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeCatalog []*templates.Manifest

func (c fakeCatalog) List() ([]*templates.Manifest, error)    { return c, nil }
func (c fakeCatalog) Get(string) (*templates.Template, error) { return nil, assert.AnError }

func (c fakeCatalog) Icon(id string) ([]byte, string, error) { return nil, "", assert.AnError }

// An app whose image has a hole the catalog knows of says so on its page and
// on the overview, cannot be dismissed, and stops once a newer image is
// deployed.
func TestAnImageWithASecurityHoleIsNamedUntilItIsUpdated(t *testing.T) {
	ctx := context.Background()
	gdb := newTestDB(t)
	svcs := newServices(gdb)
	service.UseCatalogForTest(svcs, fakeCatalog{
		{ID: "adminer", Name: "Adminer", Security: []templates.Advisory{{Images: []string{"adminer"}, Fixed: []string{"6.3.4"},
			Severity: "critical", Summary: "Anyone can run code.", Link: "https://example.com/a", Upgrade: "Back it up."}}},
		{ID: "wordpress", Name: "WordPress", Security: []templates.Advisory{{Images: []string{"wordpress"}, Fixed: []string{"7.1.5"},
			Severity: "high", Summary: "Holes.", Link: "https://example.com/w", TemplateOnly: true}}},
	})
	orgID := seedOrg(t, gdb, "acme", nil)
	project, err := svcs.Projects.Create(ctx, orgID, "Tools", "tools")
	require.NoError(t, err)
	stack := meshdb.Stack{ProjectID: project.ID, Name: "blog", TemplateID: "wordpress"}
	require.NoError(t, gdb.Create(&stack).Error)
	app := func(name, image string, status meshdb.ServiceStatus, inStack bool) meshdb.Service {
		s := meshdb.Service{ProjectID: project.ID, Name: name, Slug: name, Type: meshdb.ServiceTypeApplication, Status: status, MemoryLimit: "512Mi"}
		if inStack {
			s.StackID = &stack.ID
		}
		require.NoError(t, gdb.Create(&s).Error)
		require.NoError(t, gdb.Create(&meshdb.Deployment{ServiceID: s.ID, Status: meshdb.DeploymentSuccess, Image: image}).Error)
		return s
	}
	adminer := app("adminer", "adminer:5.5.1", meshdb.ServiceRunning, false)
	stopped := app("old", "adminer:5.5.1", meshdb.ServiceStopped, false)
	blog := app("blog", "wordpress:6.9.4-php8.4-apache", meshdb.ServiceRunning, true)
	own := app("own", "wordpress:6.9.4", meshdb.ServiceRunning, false)

	hints, err := svcs.Workloads.Hints(ctx, project.ID)
	require.NoError(t, err)
	h := hintByKind(hints[adminer.ID], service.HintSecurity)
	require.NotNil(t, h)
	assert.Equal(t, "Adminer 5.5.1 has a security hole", h.Title)
	assert.Equal(t, "Anyone can run code. It runs 5.5.1, and 6.3.4 closes the hole. Change its image on the Configuration page, then deploy. Back it up.", h.Detail)
	assert.Contains(t, hintByKind(hints[blog.ID], service.HintSecurity).Detail, "stack's file")
	assert.Empty(t, hints[stopped.ID])
	assert.Empty(t, hints[own.ID], "its own files may be newer than the image")
	assert.Error(t, svcs.Workloads.DismissHint(ctx, adminer.ID, service.HintSecurity))

	severity := func() map[string]string {
		o, err := svcs.Overview.Get(ctx, orgID, []uuid.UUID{project.ID}, true)
		require.NoError(t, err)
		out := map[string]string{}
		for _, a := range o.Attention {
			if a.Kind == "security_update" {
				out[a.Title] = a.Severity
			}
		}
		return out
	}
	assert.Equal(t, map[string]string{"Adminer 5.5.1 has a security hole": service.SeverityCritical,
		"WordPress 6.9.4 has a security hole": service.SeverityWarning}, severity())

	// A failed deploy of the fix leaves the old one running.
	require.NoError(t, gdb.Create(&meshdb.Deployment{ServiceID: adminer.ID, Status: meshdb.DeploymentFailed, Image: "adminer:6.3.4"}).Error)
	assert.Len(t, severity(), 2)
	require.NoError(t, gdb.Create(&meshdb.Deployment{ServiceID: adminer.ID, Status: meshdb.DeploymentSuccess, Image: "adminer:6.3.4"}).Error)
	assert.Len(t, severity(), 1)
}
