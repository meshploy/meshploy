package service

import (
	"context"
	"sort"

	"github.com/google/uuid"
	"github.com/meshploy/packages/db"
)

// Reachable is something a person can connect to from their own machines on
// the mesh, other than a web app: a database, or a service listening on a
// port of its own. Never its password.
type Reachable struct {
	ServiceID uuid.UUID `json:"service_id"`
	Name      string    `json:"name"`
	// Database says it is a database; Engine and Version which, and DBName
	// and DBUser what a client connects to and as (the password stays in
	// the console).
	Database bool   `json:"database"`
	Engine   string `json:"engine,omitempty"`
	Version  string `json:"version,omitempty"`
	DBName   string `json:"db_name,omitempty"`
	DBUser   string `json:"db_user,omitempty"`
	Project  string `json:"project"`
	// ProjectID is the project (or level) it is in.
	ProjectID uuid.UUID `json:"project_id"`
	// Endpoints are where it answers on the mesh, the one to use first.
	Endpoints []ReachEndpoint `json:"endpoints"`
	// Why is the reason this person may reach it.
	Why string `json:"why"`
}

// ReachEndpoint is one address and port something answers at on the mesh.
type ReachEndpoint struct {
	Host string `json:"host"`
	Port int    `json:"port"`
	// On is "gateway" for a TCP route on the gateway, or "cluster" for a
	// port answering on every cluster machine.
	On string `json:"on"`
}

// MyReach is what a person may reach from their machines in an organisation:
// for an owner or admin, everything listening on the mesh; for a member,
// what they were granted and switched on for their machines (a database only
// when switched on itself). Web apps are left out: they are opened at their
// routes.
func (s *MeshAccessService) MyReach(ctx context.Context, orgID, userID uuid.UUID, admin bool) ([]Reachable, error) {
	q := s.db.WithContext(ctx)
	var services []db.Service
	why := map[uuid.UUID]string{}
	if admin {
		if err := q.Preload("Project").Joins("JOIN projects ON projects.id = services.project_id").
			Where("projects.organization_id = ?", orgID).Find(&services).Error; err != nil {
			return nil, err
		}
		for _, svc := range services {
			why[svc.ID] = "you are an owner or admin of this workspace"
		}
	} else {
		granted, err := s.grantedServices(ctx, orgID, userID)
		if err != nil {
			return nil, err
		}
		choices, err := s.choices(ctx, orgID, userID)
		if err != nil {
			return nil, err
		}
		for _, svc := range granted {
			if ok, chosen := reaches(svc, choices); ok {
				services = append(services, svc)
				if chosen {
					why[svc.ID] = "switched on for your machines"
				} else {
					why[svc.ID] = "granted to you, and reached from your machines by default"
				}
			}
		}
	}

	gateway := s.gatewayIP(ctx, orgID)
	var out []Reachable
	for _, svc := range services {
		r := Reachable{ServiceID: svc.ID, Name: svc.Name, Database: svc.Type == db.ServiceTypeDatabase,
			Project: svc.Project.Name, ProjectID: svc.ProjectID, Why: why[svc.ID]}
		r.Endpoints = s.endpoints(ctx, svc.ID, gateway, r.Database)
		if len(r.Endpoints) == 0 {
			continue
		}
		if r.Database {
			var cfg db.DatabaseConfig
			if err := q.Where("service_id = ?", svc.ID).First(&cfg).Error; err == nil {
				r.Engine, r.Version, r.DBName, r.DBUser = string(cfg.Engine), cfg.Version, cfg.DBName, cfg.DBUser
			}
		}
		out = append(out, r)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Database != out[j].Database {
			return out[i].Database
		}
		if out[i].Project != out[j].Project {
			return out[i].Project < out[j].Project
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// endpoints are where a service answers on the mesh: its TCP routes on the
// gateway first (a fixed port chosen for it), then its NodePorts, which
// answer on every cluster machine and are given at the gateway. A web app's
// HTTP ports are left out unless it is a database: a web app is opened at its
// routes.
func (s *MeshAccessService) endpoints(ctx context.Context, svcID uuid.UUID, gateway string, database bool) []ReachEndpoint {
	if gateway == "" {
		return nil
	}
	q := s.db.WithContext(ctx)
	var out []ReachEndpoint
	var tcp []db.TCPRoute
	q.Where("service_id = ? AND zone <> ?", svcID, db.TCPZoneLocal).Order("gateway_port").Find(&tcp)
	for _, t := range tcp {
		out = append(out, ReachEndpoint{Host: gateway, Port: t.GatewayPort, On: "gateway"})
	}
	var ports []db.ServicePort
	q.Where("service_id = ? AND is_public AND node_port > 0", svcID).Order("node_port").Find(&ports)
	for _, p := range ports {
		if p.IsHTTP && !database {
			continue
		}
		out = append(out, ReachEndpoint{Host: gateway, Port: p.NodePort, On: "cluster"})
	}
	return out
}

// gatewayIP is the mesh address of the organisation's gateway, where its TCP
// routes and NodePorts answer; empty with no gateway on the mesh.
func (s *MeshAccessService) gatewayIP(ctx context.Context, orgID uuid.UUID) string {
	var n db.Node
	q := s.db.WithContext(ctx).Where("k3s_role = ? AND removal_requested_at IS NULL", db.K3sRoleServer)
	if err := q.Where("organization_id = ?", orgID).First(&n).Error; err == nil {
		return n.TailscaleIP
	}
	// A pool's organisations share the gateway of the install.
	if err := s.db.WithContext(ctx).Where("k3s_role = ? AND removal_requested_at IS NULL", db.K3sRoleServer).
		Order("created_at").First(&n).Error; err == nil {
		return n.TailscaleIP
	}
	return ""
}
