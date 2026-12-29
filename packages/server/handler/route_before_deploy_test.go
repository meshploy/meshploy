package handler

import (
	"testing"

	"github.com/google/uuid"
	"github.com/meshploy/packages/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The console offers a service's route from the moment the service exists, so
// one asked for before the first deploy is kept and waits for it.
func TestARouteMayBeAddedBeforeTheFirstDeploy(t *testing.T) {
	h, orgID, admin, _ := setupClusterAuthz(t)
	gdb := h.svc.DB
	org := uuid.MustParse(orgID)
	var project db.Project
	require.NoError(t, gdb.First(&project, "organization_id = ?", org).Error)
	domain := db.Domain{OrganizationID: org, BaseDomain: "early.dev", InternalSubdomain: "internal",
		PreviewSubdomain: "preview", Verified: true, VerifyToken: "t"}
	require.NoError(t, gdb.Create(&domain).Error)
	web := db.Service{ProjectID: project.ID, Name: "web", Type: db.ServiceTypeApplication}
	require.NoError(t, gdb.Create(&web).Error)
	require.NoError(t, gdb.Create(&db.ServicePort{ServiceID: web.ID, Name: "http", Port: 3000,
		IsHTTP: true, IsPublic: true, IsPrimary: true}).Error)

	for name, published := range map[string]*bool{"live": nil, "paused": new(bool)} {
		in := &CreateRouteInput{OrgID: orgID, ProjectID: project.ID.String()}
		domainID, serviceID := domain.ID.String(), web.ID.String()
		in.Body.DomainID, in.Body.Zone, in.Body.Subdomain, in.Body.Published = &domainID, "public", name, published
		in.Body.Targets = append(in.Body.Targets, struct {
			Path            string  `json:"path"`
			StripPath       bool    `json:"strip_path"`
			ServiceID       *string `json:"service_id,omitempty"`
			ServicePortID   *string `json:"service_port_id,omitempty"`
			NodeID          *string `json:"node_id,omitempty"`
			TargetIP        *string `json:"target_ip,omitempty"`
			TargetTLS       *bool   `json:"target_tls,omitempty" doc:"The target speaks HTTPS, so the hop to it does too. Address targets only"`
			Port            *int    `json:"port,omitempty"`
			RedirectRouteID *string `json:"redirect_route_id,omitempty"`
			RedirectCode    *int    `json:"redirect_code,omitempty"`
		}{Path: "/", ServiceID: &serviceID})
		out, err := h.CreateRoute(admin, in)
		require.NoError(t, err, name)
		assert.False(t, out.Body.Published, "%s: nothing to serve yet", name)
		assert.Equal(t, name == "live", out.Body.AwaitingDeploy, "%s: only a route asked to be live waits for the deploy", name)
	}
}
