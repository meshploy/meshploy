package service

import (
	"context"
	"errors"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"github.com/meshploy/packages/db"
	"gorm.io/gorm"
)

type PermissionService struct {
	db *gorm.DB
}

type PermissionWithUser struct {
	UserID    uuid.UUID         `json:"user_id"`
	UserName  string            `json:"user_name"`
	UserEmail string            `json:"user_email"`
	Action    db.ResourceAction `json:"action"`
	// Via is where a derived grant comes from; nil for a direct grant, the
	// only kind that is given or removed here.
	Via *GrantVia `json:"via,omitempty"`
}

// PermissionWithContext enriches a grant with the resource's display name and
// parent project ID (for service/stack/job grants resolved via JOIN).
type PermissionWithContext struct {
	ID              uuid.UUID         `json:"id"`
	ResourceType    db.ResourceType   `json:"resource_type"`
	ResourceID      uuid.UUID         `json:"resource_id"`
	Action          db.ResourceAction `json:"action"`
	ResourceName    string            `json:"resource_name,omitempty"`
	ParentProjectID *uuid.UUID        `json:"parent_project_id,omitempty"`
	// Via is where a derived grant comes from; nil for a direct grant.
	Via *GrantVia `json:"via,omitempty"`
}

// Grant creates a permission grant. No-ops if the grant already exists or if
// the target user is already an admin/owner (grants are redundant for them).
func (s *PermissionService) Grant(ctx context.Context, orgID, userID, resourceID uuid.UUID, resourceType db.ResourceType, action db.ResourceAction) error {
	isAdmin, err := s.IsAdminOrOwner(ctx, orgID, userID)
	if err != nil {
		return err
	}
	if isAdmin {
		return nil
	}
	if err := resourceInOrg(ctx, s.db, orgID, resourceType, resourceID); err != nil {
		return err
	}
	perm := db.ResourcePermission{
		OrganizationID: orgID,
		UserID:         userID,
		ResourceType:   resourceType,
		ResourceID:     resourceID,
		Action:         action,
	}
	// Where(perm) leaves out the empty Source, so it is named: a direct grant
	// is found among direct grants only.
	return s.db.WithContext(ctx).Where(perm).Where("source = ''").FirstOrCreate(&perm).Error
}

// Revoke removes a direct permission grant. A grant derived from another
// source stays: its source removes it.
func (s *PermissionService) Revoke(ctx context.Context, orgID, userID, resourceID uuid.UUID, resourceType db.ResourceType, action db.ResourceAction) error {
	tx := s.db.WithContext(ctx).
		Where("organization_id = ? AND user_id = ? AND resource_type = ? AND resource_id = ? AND action = ? AND source = ''",
			orgID, userID, resourceType, resourceID, action).
		Delete(&db.ResourcePermission{})
	if tx.Error != nil {
		return tx.Error
	}
	return nil
}

// RevokeAll removes all permission grants for a user in an org.
// Called when a member is removed from the org.
func (s *PermissionService) RevokeAll(ctx context.Context, orgID, userID uuid.UUID) error {
	return s.db.WithContext(ctx).
		Where("organization_id = ? AND user_id = ?", orgID, userID).
		Delete(&db.ResourcePermission{}).Error
}

// RevokeForResource removes all permission grants targeting a specific resource.
// Called when a resource (service, stack, job, project, volume) is deleted.
func (s *PermissionService) RevokeForResource(ctx context.Context, orgID uuid.UUID, resourceType db.ResourceType, resourceID uuid.UUID) error {
	return s.db.WithContext(ctx).
		Where("organization_id = ? AND resource_type = ? AND resource_id = ?", orgID, resourceType, resourceID).
		Delete(&db.ResourcePermission{}).Error
}

// ListForUser returns all permission grants for a user, enriched with resource
// names and parent project IDs resolved via JOIN for service/stack/job grants.
func (s *PermissionService) ListForUser(ctx context.Context, orgID, userID uuid.UUID) ([]PermissionWithContext, error) {
	var rows []struct {
		ID              uuid.UUID
		ResourceType    db.ResourceType
		ResourceID      uuid.UUID
		Action          db.ResourceAction
		ResourceName    *string
		ParentProjectID *uuid.UUID
		Source          string
	}
	err := s.db.WithContext(ctx).Raw(`
		SELECT rp.id, rp.resource_type, rp.resource_id, rp.action, rp.source,
		       COALESCE(s.name, st.name, j.name)                         AS resource_name,
		       COALESCE(s.project_id, st.project_id, j.project_id)       AS parent_project_id
		FROM resource_permissions rp
		LEFT JOIN services s  ON rp.resource_type = 'service' AND s.id  = rp.resource_id
		LEFT JOIN stacks   st ON rp.resource_type = 'stack'   AND st.id = rp.resource_id
		LEFT JOIN jobs     j  ON rp.resource_type = 'job'     AND j.id  = rp.resource_id
		WHERE rp.organization_id = ? AND rp.user_id = ?
		ORDER BY rp.resource_type, rp.action
	`, orgID, userID).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make([]PermissionWithContext, len(rows))
	for i, r := range rows {
		out[i] = PermissionWithContext{
			ID:              r.ID,
			ResourceType:    r.ResourceType,
			ResourceID:      r.ResourceID,
			Action:          r.Action,
			ParentProjectID: r.ParentProjectID,
			Via:             grantVia(ctx, r.Source),
		}
		if r.ResourceName != nil {
			out[i].ResourceName = *r.ResourceName
		}
	}
	return out, nil
}

// ListForResource returns the organization's members with any permission
// grant on a resource. A person who is not a member (someone an app is shared
// with) holds a view grant so the gate lets them open it, but can never use
// the console, so they are not listed among the people who manage it.
func (s *PermissionService) ListForResource(ctx context.Context, orgID uuid.UUID, resourceType db.ResourceType, resourceID uuid.UUID) ([]PermissionWithUser, error) {
	var rows []struct {
		UserID   uuid.UUID
		Username string
		Email    string
		Action   db.ResourceAction
		Source   string
	}
	err := s.db.WithContext(ctx).Raw(`
		SELECT rp.user_id, u.username, u.email, rp.action, rp.source
		FROM resource_permissions rp
		JOIN users u ON u.id = rp.user_id
		JOIN organization_members om ON om.user_id = rp.user_id AND om.organization_id = rp.organization_id
		WHERE rp.organization_id = ? AND rp.resource_type = ? AND rp.resource_id = ?
		ORDER BY u.username, rp.action
	`, orgID, resourceType, resourceID).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	result := make([]PermissionWithUser, len(rows))
	for i, r := range rows {
		result[i] = PermissionWithUser{
			UserID:    r.UserID,
			UserName:  r.Username,
			UserEmail: r.Email,
			Action:    r.Action,
			Via:       grantVia(ctx, r.Source),
		}
	}
	return result, nil
}

// CheckAccess returns nil if the caller can perform action on the resource.
// Flow: membership check → project ownership check → admin bypass → grant check.
// The project ownership check runs before the admin bypass to prevent cross-org
// IDOR where an admin passes orgId=A but projectId=B_proj (from org B).
func (s *PermissionService) CheckAccess(ctx context.Context, orgID, userID, resourceID uuid.UUID, resourceType db.ResourceType, action db.ResourceAction, parentProjectID *uuid.UUID) error {
	role, err := s.locate(ctx, orgID, userID, resourceID, resourceType, parentProjectID)
	if err != nil {
		return err
	}
	return s.granted(ctx, role, orgID, userID, resourceID, resourceType, action, parentProjectID)
}

// locate is the caller's role, once the resource is found where it is named.
func (s *PermissionService) locate(ctx context.Context, orgID, userID, resourceID uuid.UUID, resourceType db.ResourceType, parentProjectID *uuid.UUID) (db.MemberRole, error) {
	var member db.OrganizationMember
	if err := s.db.WithContext(ctx).
		Where("organization_id = ? AND user_id = ?", orgID, userID).
		First(&member).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", errForbidden
		}
		return "", err
	}

	// Verify the parent project belongs to this org before any role bypass.
	if parentProjectID != nil {
		var count int64
		if err := s.db.WithContext(ctx).Model(&db.Project{}).
			Where("id = ? AND organization_id = ?", *parentProjectID, orgID).
			Count(&count).Error; err != nil {
			return "", err
		}
		if count == 0 {
			return "", errElsewhere
		}
	}

	// What is named under a project is that project's: no role and no grant on
	// one project reaches a service, stack, job or route of another, wherever
	// the other is. Checked here, once, so no handler has to remember it.
	if sc, scoped := projectScoped[resourceType]; scoped && parentProjectID != nil {
		if ok, err := sc.holds(ctx, s.db, *parentProjectID, resourceID); err != nil {
			return "", err
		} else if !ok {
			return "", errElsewhere
		}
	}

	return member.Role, nil
}

// granted is whether role, or a grant, allows action on what locate found.
func (s *PermissionService) granted(ctx context.Context, role db.MemberRole, orgID, userID, resourceID uuid.UUID, resourceType db.ResourceType, action db.ResourceAction, parentProjectID *uuid.UUID) error {
	if role == db.RoleOwner || role == db.RoleAdmin {
		return nil
	}

	// Direct resource grant
	if ok, err := s.hasGrant(ctx, orgID, userID, resourceID, action, resourceType); err != nil {
		return err
	} else if ok {
		return nil
	}

	// Project-level fallback grant
	if parentProjectID != nil {
		covering := []db.ResourceType{db.ResourceProject}
		if resourceType != db.ResourceProject {
			// Production alone opens what is in it, never the project itself.
			covering = append(covering, db.ResourceProduction)
		}
		if ok, err := s.hasGrant(ctx, orgID, userID, *parentProjectID, action, covering...); err != nil {
			return err
		} else if ok {
			return nil
		}
		// An environment level is part of its project: a grant on the project
		// covers every level of it.
		var level db.Project
		if err := s.db.WithContext(ctx).Select("parent_project_id").
			First(&level, "id = ?", *parentProjectID).Error; err == nil && level.ParentProjectID != nil {
			if ok, err := s.hasGrant(ctx, orgID, userID, *level.ParentProjectID, action, db.ResourceProject); err != nil {
				return err
			} else if ok {
				return nil
			}
		}
	}

	return errForbidden
}

var errForbidden = errors.New("access denied")

// errElsewhere is a project or resource that is not where it is named: not
// found, as one that exists nowhere, so the refusal tells nothing.
var errElsewhere = huma.Error404NotFound("resource not found")

// Actions is what userID may do to one resource, each action checked as the
// server checks it, so a page offers only what will be allowed.
func (s *PermissionService) Actions(ctx context.Context, orgID, userID, resourceID uuid.UUID, resourceType db.ResourceType, parentProjectID *uuid.UUID) []db.ResourceAction {
	out := []db.ResourceAction{}
	role, err := s.locate(ctx, orgID, userID, resourceID, resourceType, parentProjectID)
	if err != nil {
		return out
	}
	for _, a := range []db.ResourceAction{db.ActionView, db.ActionDeploy, db.ActionCreate, db.ActionUpdate, db.ActionDelete} {
		if s.granted(ctx, role, orgID, userID, resourceID, resourceType, a, parentProjectID) == nil {
			out = append(out, a)
		}
	}
	return out
}

// InnerGrants is what a member was granted inside one project without a grant
// on the project itself: the services, stacks and jobs they may open, by id.
type InnerGrants struct {
	Services map[uuid.UUID]bool
	Stacks   map[uuid.UUID]bool
	Jobs     map[uuid.UUID]bool
}

// Empty is no grant inside the project at all.
func (g InnerGrants) Empty() bool {
	return len(g.Services) == 0 && len(g.Stacks) == 0 && len(g.Jobs) == 0
}

// GrantsInProject is what userID was granted on the services, stacks and jobs
// of projectID, a project of orgID, whatever the action. Such a member sees
// the project listed and opens it limited to these (VisibleProjectIDs).
func (s *PermissionService) GrantsInProject(ctx context.Context, orgID, userID, projectID uuid.UUID) (InnerGrants, error) {
	out := InnerGrants{Services: map[uuid.UUID]bool{}, Stacks: map[uuid.UUID]bool{}, Jobs: map[uuid.UUID]bool{}}
	for _, k := range []struct {
		rt    db.ResourceType
		table string
		into  map[uuid.UUID]bool
	}{{db.ResourceService, "services", out.Services}, {db.ResourceStack, "stacks", out.Stacks}, {db.ResourceJob, "jobs", out.Jobs}} {
		var ids []uuid.UUID
		if err := s.db.WithContext(ctx).Model(&db.ResourcePermission{}).
			Joins("JOIN "+k.table+" r ON r.id = resource_permissions.resource_id").
			Joins("JOIN projects p ON p.id = r.project_id AND p.organization_id = resource_permissions.organization_id").
			Where("resource_permissions.organization_id = ? AND resource_permissions.user_id = ? AND resource_permissions.resource_type = ? AND r.project_id = ?",
				orgID, userID, k.rt, projectID).
			Distinct().Pluck("resource_permissions.resource_id", &ids).Error; err != nil {
			return out, err
		}
		for _, id := range ids {
			k.into[id] = true
		}
	}
	return out, nil
}

// IsAdminOrOwner returns true if the user is owner or admin of the org.
func (s *PermissionService) IsAdminOrOwner(ctx context.Context, orgID, userID uuid.UUID) (bool, error) {
	var m db.OrganizationMember
	if err := s.db.WithContext(ctx).
		Where("organization_id = ? AND user_id = ?", orgID, userID).
		First(&m).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, nil
		}
		return false, err
	}
	return m.Role == db.RoleOwner || m.Role == db.RoleAdmin, nil
}

// VisibleProjectIDs returns the set of project IDs a member can see.
// Includes projects with a grant on them or on their production alone AND projects that are parent
// of any service/stack/job the user has a grant on.
// Returns (nil, true, nil) for admins/owners - caller should skip filtering.
func (s *PermissionService) VisibleProjectIDs(ctx context.Context, orgID, userID uuid.UUID) (map[uuid.UUID]bool, bool, error) {
	admin, err := s.IsAdminOrOwner(ctx, orgID, userID)
	if err != nil {
		return nil, false, err
	}
	if admin {
		return nil, true, nil
	}
	var ids []uuid.UUID
	err = s.db.WithContext(ctx).Raw(`
		SELECT resource_id FROM resource_permissions
		WHERE organization_id = ? AND user_id = ? AND resource_type IN ('project', 'production')
		UNION
		SELECT s.project_id FROM resource_permissions rp
		JOIN services s ON s.id = rp.resource_id
		WHERE rp.organization_id = ? AND rp.user_id = ? AND rp.resource_type = 'service'
		UNION
		SELECT st.project_id FROM resource_permissions rp
		JOIN stacks st ON st.id = rp.resource_id
		WHERE rp.organization_id = ? AND rp.user_id = ? AND rp.resource_type = 'stack'
		UNION
		SELECT j.project_id FROM resource_permissions rp
		JOIN jobs j ON j.id = rp.resource_id
		WHERE rp.organization_id = ? AND rp.user_id = ? AND rp.resource_type = 'job'
	`, orgID, userID, orgID, userID, orgID, userID, orgID, userID).Scan(&ids).Error
	if err != nil {
		return nil, false, err
	}
	result := make(map[uuid.UUID]bool, len(ids))
	for _, id := range ids {
		result[id] = true
	}
	if len(ids) == 0 {
		return result, false, nil
	}
	// Environment levels, both ways. A grant inside a level makes its project
	// visible, since the projects list shows projects and never levels. And a
	// grant on the project itself reaches its levels, as CheckAccess lets it;
	// a grant on one of its services does not.
	var levels []db.Project
	if err := s.db.WithContext(ctx).Select("id", "parent_project_id").
		Where("id IN ? AND parent_project_id IS NOT NULL", ids).
		Find(&levels).Error; err != nil {
		return nil, false, err
	}
	for _, l := range levels {
		result[*l.ParentProjectID] = true
	}
	var granted []uuid.UUID
	if err := s.db.WithContext(ctx).Model(&db.ResourcePermission{}).
		Where("organization_id = ? AND user_id = ? AND resource_type = ?", orgID, userID, db.ResourceProject).
		Pluck("resource_id", &granted).Error; err != nil {
		return nil, false, err
	}
	if len(granted) > 0 {
		var below []uuid.UUID
		if err := s.db.WithContext(ctx).Model(&db.Project{}).
			Where("parent_project_id IN ?", granted).
			Pluck("id", &below).Error; err != nil {
			return nil, false, err
		}
		for _, id := range below {
			result[id] = true
		}
	}
	return result, false, nil
}

// hasGrant is whether userID holds action on resourceID as any of resourceTypes.
func (s *PermissionService) hasGrant(ctx context.Context, orgID, userID, resourceID uuid.UUID, action db.ResourceAction, resourceTypes ...db.ResourceType) (bool, error) {
	var perm db.ResourcePermission
	err := s.db.WithContext(ctx).
		Where("organization_id = ? AND user_id = ? AND resource_type IN ? AND resource_id = ? AND action = ?",
			orgID, userID, resourceTypes, resourceID, action).
		First(&perm).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	return err == nil, err
}
