package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/meshploy/packages/db"
)

// Limits are what an operator who runs installs for other people may cap in
// each organisation: the machines that run its apps, and the people in it.
// Zero is no limit, which is what an install has unless its operator sets one
// (MACHINE_LIMIT, PEOPLE_LIMIT).
type Limits struct {
	// Machines counts every machine that can run apps, the cluster's server
	// included. A machine that only joins the network (a laptop reaching the
	// apps) is not counted.
	Machines int
	// People counts the organisation's people, its owner included, and the
	// invitations still waiting: each one is a place someone may take. Agents
	// are not counted.
	People int
}

// SetLimits sets the limits every organisation is held to.
func (s *Services) SetLimits(l Limits) { s.Nodes.limits, s.Orgs.limits = l, l }

// ErrLimitReached is a machine or a person the organisation's limit has no
// room for. Its text says which limit, for the person who met it.
var ErrLimitReached = errors.New("limit reached")

type limitError struct{ msg string }

func (e *limitError) Error() string        { return e.msg }
func (e *limitError) Is(target error) bool { return target == ErrLimitReached }

// checkMachineLimit refuses one more machine that can run apps when the
// organisation already has as many as its limit allows. A machine that only
// joins the network passes.
func checkMachineLimit(ctx context.Context, tx *gorm.DB, l Limits, orgID uuid.UUID, role db.MeshRole) error {
	if l.Machines <= 0 || role == db.MeshRoleMesh {
		return nil
	}
	var n int64
	if err := tx.WithContext(ctx).Model(&db.Node{}).
		Where("organization_id = ? AND mesh_role <> ?", orgID, db.MeshRoleMesh).Count(&n).Error; err != nil {
		return err
	}
	if int(n) >= l.Machines {
		return &limitError{fmt.Sprintf("This workspace's plan allows %d machines that run apps, and it has %d. Remove one or change the plan to add another.", l.Machines, n)}
	}
	return nil
}

// checkPeopleLimit refuses one more person when the organisation's people
// and waiting invitations already fill its limit. invited is whether the
// person arriving holds one of those invitations, whose place is already
// counted.
func checkPeopleLimit(ctx context.Context, tx *gorm.DB, l Limits, orgID uuid.UUID, invited bool) error {
	if l.People <= 0 {
		return nil
	}
	var members, waiting int64
	if err := tx.WithContext(ctx).Model(&db.OrganizationMember{}).
		Joins("JOIN users ON users.id = organization_members.user_id").
		Where("organization_members.organization_id = ? AND users.kind <> ?", orgID, db.UserAgent).
		Count(&members).Error; err != nil {
		return err
	}
	if err := tx.WithContext(ctx).Model(&db.OrgInvitation{}).
		Where("org_id = ? AND accepted_at IS NULL AND expires_at > ?", orgID, time.Now()).
		Count(&waiting).Error; err != nil {
		return err
	}
	taken := members + waiting
	if invited {
		taken-- // the arriving person's own invitation
	}
	if int(taken) >= l.People {
		return &limitError{fmt.Sprintf("This workspace's plan allows %d people, you included, and invitations still waiting count. Remove someone or an invitation, or change the plan, to add another.", l.People)}
	}
	return nil
}
