package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/meshploy/packages/db"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

// ErrSingleOrganization refuses a second organization. Community runs one per
// server: the first registration creates it and everyone else joins it by
// invitation.
var ErrSingleOrganization = errors.New("this server already has its organization; Community runs one organization per server")

// ErrAlreadyMember is adding someone who is here already: a second membership
// would give them a second role, and which one counts would be chance.
var ErrAlreadyMember = errors.New("this person is already a member of this organization")

type OrgService struct {
	db *gorm.DB
	// limits is PEOPLE_LIMIT: how many people an org may have.
	limits Limits
	// notif reports who joined. Assigned after construction in service.New.
	notif *NotificationService
	// email sends invitations. Nil sends none, as does an org with no SMTP
	// settings: the inviter passes the link on.
	email *EmailConfigService
	// sessions signs out someone removed from their last organisation.
	sessions *ConsoleSessionService
}

type CreateOrgInput struct {
	Name string
	Slug string
}

type UpdateOrgInput struct {
	Name string
}

type AddMemberInput struct {
	Email string
	Role  db.MemberRole
}

func (s *OrgService) ListForUser(ctx context.Context, userID uuid.UUID) ([]db.Organization, error) {
	orgs := make([]db.Organization, 0)
	err := s.db.WithContext(ctx).
		Joins("JOIN organization_members ON organization_members.organization_id = organizations.id").
		Where("organization_members.user_id = ?", userID).
		Find(&orgs).Error
	return orgs, err
}

// First returns the server's first organization, the one the first
// registration created: the organization whose owner owns the server, and
// whose admins may act for it. gorm.ErrRecordNotFound when there is none.
func (s *OrgService) First(ctx context.Context) (*db.Organization, error) {
	return firstOrganization(ctx, s.db)
}

func firstOrganization(ctx context.Context, conn *gorm.DB) (*db.Organization, error) {
	var org db.Organization
	if err := conn.WithContext(ctx).Order("created_at ASC, id ASC").First(&org).Error; err != nil {
		return nil, err
	}
	return &org, nil
}

func (s *OrgService) Get(ctx context.Context, orgID uuid.UUID) (*db.Organization, error) {
	var org db.Organization
	err := s.db.WithContext(ctx).First(&org, "id = ?", orgID).Error
	return &org, err
}

// Create makes an organization owned by userID, only on a server that has none.
//
// Community runs one organization per server, by product decision. The schema
// and the API are org-scoped throughout, so a paid edition can lift this
// without a migration; until one does, a second organization would only split
// the server between owners: its owner would hold nothing on the server
// (IsInstanceOwner is the first organization's owner) while looking like an
// owner everywhere else. A server with none, after its organization was
// deleted, may make one again.
func (s *OrgService) Create(ctx context.Context, userID uuid.UUID, in CreateOrgInput) (*db.Organization, error) {
	var org *db.Organization
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var n int64
		if err := tx.Model(&db.Organization{}).Count(&n).Error; err != nil {
			return err
		}
		if n > 0 {
			return ErrSingleOrganization
		}
		org = &db.Organization{Name: in.Name, Slug: in.Slug}
		if err := tx.Create(org).Error; err != nil {
			return err
		}
		return tx.Create(&db.OrganizationMember{
			OrganizationID: org.ID,
			UserID:         userID,
			Role:           db.RoleOwner,
		}).Error
	})
	return org, err
}

func (s *OrgService) Update(ctx context.Context, orgID uuid.UUID, in UpdateOrgInput) (*db.Organization, error) {
	var org db.Organization
	err := s.db.WithContext(ctx).First(&org, "id = ?", orgID).Error
	if err != nil {
		return nil, err
	}
	err = s.db.WithContext(ctx).Model(&org).Update("name", in.Name).Error
	return &org, err
}

func (s *OrgService) Delete(ctx context.Context, orgID uuid.UUID) error {
	return s.db.WithContext(ctx).Delete(&db.Organization{}, "id = ?", orgID).Error
}

func (s *OrgService) ListMembers(ctx context.Context, orgID uuid.UUID) ([]db.OrganizationMember, error) {
	members := make([]db.OrganizationMember, 0)
	err := s.db.WithContext(ctx).Preload("User").Where("organization_id = ?", orgID).Find(&members).Error
	return members, err
}

// MembersElsewhere are the members of orgID who belong to another organization
// too.
func (s *OrgService) MembersElsewhere(ctx context.Context, orgID uuid.UUID) ([]uuid.UUID, error) {
	var ids []uuid.UUID
	q := s.db.WithContext(ctx).Model(&db.OrganizationMember{})
	err := q.Where("organization_id <> ? AND user_id IN (?)", orgID,
		s.db.Model(&db.OrganizationMember{}).Select("user_id").Where("organization_id = ?", orgID)).
		Distinct().Pluck("user_id", &ids).Error
	return ids, err
}

// belongsElsewhere is whether userID is in an organization other than orgID,
// where an admin of orgID has no say over them.
func belongsElsewhere(q *gorm.DB, userID, orgID uuid.UUID) (bool, error) {
	var n int64
	err := q.Model(&db.OrganizationMember{}).Where("user_id = ? AND organization_id <> ?", userID, orgID).Count(&n).Error
	return n > 0, err
}

func (s *OrgService) AddMember(ctx context.Context, orgID uuid.UUID, in AddMemberInput) (*db.OrganizationMember, error) {
	if err := checkPeopleLimit(ctx, s.db, s.limits, orgID, false); err != nil {
		return nil, err
	}
	var user db.User
	if err := s.db.WithContext(ctx).Where("email = ?", in.Email).First(&user).Error; err != nil {
		return nil, err
	}
	var n int64
	if err := s.db.WithContext(ctx).Model(&db.OrganizationMember{}).Where("organization_id = ? AND user_id = ?", orgID, user.ID).Count(&n).Error; err != nil {
		return nil, err
	}
	if n > 0 {
		return nil, ErrAlreadyMember
	}
	member := &db.OrganizationMember{
		OrganizationID: orgID,
		UserID:         user.ID,
		Role:           in.Role,
	}
	if err := s.db.WithContext(ctx).Create(member).Error; err != nil {
		return nil, err
	}
	member.User = user
	return member, nil
}

// ErrOwnerMembership refuses removing an organization's owner, or giving them
// another role.
var ErrOwnerMembership = errors.New("the owner cannot be removed or given another role")

// refuseOwner is ErrOwnerMembership when userID owns the organization. It
// asks for the owner's membership itself rather than reading one of the
// person's, so nothing else they hold there can stand in for it.
func refuseOwner(tx *gorm.DB, orgID, userID uuid.UUID) error {
	var n int64
	if err := tx.Model(&db.OrganizationMember{}).
		Where("organization_id = ? AND user_id = ? AND role = ?", orgID, userID, db.RoleOwner).
		Count(&n).Error; err != nil {
		return err
	}
	if n > 0 {
		return ErrOwnerMembership
	}
	return nil
}

func (s *OrgService) UpdateMemberRole(ctx context.Context, orgID, userID uuid.UUID, role db.MemberRole) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := refuseOwner(tx, orgID, userID); err != nil {
			return err
		}
		return tx.Model(&db.OrganizationMember{}).
			Where("organization_id = ? AND user_id = ?", orgID, userID).
			Update("role", role).Error
	})
}

// MemberLeaving is what an admin chose to take away with someone who leaves:
// their machines that leave the mesh, and the agent tokens they created that
// stop working.
type MemberLeaving struct {
	Nodes       []uuid.UUID `json:"remove_nodes,omitempty" doc:"Their machines on the mesh that leave it with them"`
	AgentTokens []uuid.UUID `json:"revoke_agent_tokens,omitempty" doc:"Agent tokens they created that are revoked"`
}

// Once is what was chosen with each id named once, in order.
func (l MemberLeaving) Once() MemberLeaving {
	once := func(ids []uuid.UUID) []uuid.UUID {
		out := []uuid.UUID{}
		for _, id := range ids {
			if !slices.Contains(out, id) {
				out = append(out, id)
			}
		}
		return out
	}
	return MemberLeaving{Nodes: once(l.Nodes), AgentTokens: once(l.AgentTokens)}
}

// ErrNotTheirs is a machine or an agent token chosen to go with someone that
// is not theirs to take: another person's, or a machine of the cluster.
var ErrNotTheirs = errors.New("only their own machines on the mesh, and the agent tokens they created, can go with them")

// ErrAgentMembership refuses removing an agent as one removes a person, which
// would leave its account and its keys behind, out of anyone's reach.
var ErrAgentMembership = errors.New("an agent is not removed as a member: delete it on the Connectors page, which ends its keys too")

// tookAll is ErrNotTheirs unless the update res matched each of ids.
func tookAll(res *gorm.DB, ids []uuid.UUID) error {
	if res.Error == nil && res.RowsAffected != int64(len(ids)) {
		return ErrNotTheirs
	}
	return res.Error
}

// RemoveMember removes a person with what take names.
func (s *OrgService) RemoveMember(ctx context.Context, orgID, userID uuid.UUID, take MemberLeaving) error {
	take = take.Once()
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := refuseOwner(tx, orgID, userID); err != nil {
			return err
		}
		var agents int64
		if err := tx.Model(&db.User{}).Where("id = ? AND kind = ?", userID, db.UserAgent).Count(&agents).Error; err != nil {
			return err
		}
		if agents > 0 {
			return ErrAgentMembership
		}
		if len(take.Nodes) > 0 {
			if err := tookAll(tx.Model(&db.Node{}).
				// One already leaving is theirs too, and keeps when it was asked.
				Where("id IN ? AND organization_id = ? AND owner_id = ? AND mesh_role = ?", take.Nodes, orgID, userID, db.MeshRoleMesh).
				Update("removal_requested_at", gorm.Expr("COALESCE(removal_requested_at, ?)", time.Now())), take.Nodes); err != nil {
				return err
			}
		}
		if len(take.AgentTokens) > 0 {
			if err := tookAll(tx.Model(&db.AgentToken{}).
				// One revoked meanwhile is theirs too, and keeps when it was.
				Where("id IN ? AND created_by = ? AND agent_id IN (?)", take.AgentTokens, userID,
					tx.Model(&db.OrganizationMember{}).Select("user_id").Where("organization_id = ?", orgID)).
				Update("revoked_at", gorm.Expr("COALESCE(revoked_at, ?)", time.Now())), take.AgentTokens); err != nil {
				return err
			}
		}
		if err := tx.Where("organization_id = ? AND user_id = ?", orgID, userID).
			Delete(&db.OrganizationMember{}).Error; err != nil {
			return err
		}
		if err := tx.Where("phone AND used_at IS NULL AND organization_id = ? AND created_by = ?", orgID, userID).
			Delete(&db.NodeProvisioningToken{}).Error; err != nil {
			return err
		}
		// Their phones leave the network with them, through the removal worker,
		// which retries until Headscale drops the peer. Their other machines
		// stay as the organisation's, for an admin to give to someone else. One
		// leaving is no longer theirs either, should its removal be cancelled.
		if err := tx.Model(&db.Node{}).
			Where("organization_id = ? AND owner_id = ? AND os = ? AND removal_requested_at IS NULL", orgID, userID, db.NodeOSPhone).
			Update("removal_requested_at", time.Now()).Error; err != nil {
			return err
		}
		if err := tx.Model(&db.Node{}).
			Where("organization_id = ? AND owner_id = ?", orgID, userID).
			Update("owner_id", nil).Error; err != nil {
			return err
		}
		// Left with no organisation, their sign-ins open nothing: they end.
		elsewhere, err := belongsElsewhere(tx, userID, orgID)
		if err != nil {
			return err
		}
		if !elsewhere {
			if _, err := s.sessions.revokeOthers(ctx, tx, userID, uuid.Nil); err != nil {
				return err
			}
			// Before the tokens: a login being collected right now has made its
			// token by the time this returns, or never will.
			if err := tx.Where("user_id = ? AND status = ?", userID, db.CLILoginApproved).Delete(&db.CLILogin{}).Error; err != nil {
				return err
			}
			if err := tx.Model(&db.CLIToken{}).Where("user_id = ? AND revoked_at IS NULL", userID).Update("revoked_at", time.Now()).Error; err != nil {
				return err
			}
		}
		// Their assistants here, as them or as an agent they chose, would
		// otherwise keep acting after they left.
		var grants []uuid.UUID
		if err := tx.Model(&db.OAuthGrant{}).Where("organization_id = ? AND (approved_by = ? OR principal_id = ?) AND revoked_at IS NULL", orgID, userID, userID).
			Pluck("id", &grants).Error; err != nil {
			return err
		}
		if err := revokeGrants(tx, grants); err != nil {
			return err
		}
		// Clean up all resource grants so re-invitation starts with a clean slate.
		return forgetMemberGrants(ctx, tx, orgID, userID)
	})
	// Again now that it is committed: a request made meanwhile still found
	// their sessions live, and kept that check.
	s.sessions.forgetUser(userID)
	return err
}

// StoreHeadscalePreAuthKey encrypts and persists a Headscale preauth key on the org record.
func (s *OrgService) StoreHeadscalePreAuthKey(ctx context.Context, orgID uuid.UUID, key string, expiry time.Time) error {
	return s.db.WithContext(ctx).Model(&db.Organization{}).
		Where("id = ?", orgID).
		Updates(map[string]any{
			"headscale_pre_auth_key":        db.EncryptedString(key),
			"headscale_pre_auth_key_expiry": expiry,
		}).Error
}

// ClearHeadscalePreAuthKey removes the stored Headscale preauth key from the org record.
func (s *OrgService) ClearHeadscalePreAuthKey(ctx context.Context, orgID uuid.UUID) error {
	return s.db.WithContext(ctx).Model(&db.Organization{}).
		Where("id = ?", orgID).
		Updates(map[string]any{
			"headscale_pre_auth_key":        db.EncryptedString(""),
			"headscale_pre_auth_key_expiry": nil,
		}).Error
}

// AdminOfAny says whether a person is an owner or admin of some organisation,
// for what belongs to the whole server rather than to one: the template
// catalog.
func (s *OrgService) AdminOfAny(ctx context.Context, userID uuid.UUID) bool {
	var n int64
	s.db.WithContext(ctx).Model(&db.OrganizationMember{}).
		Where("user_id = ? AND role IN ?", userID, []db.MemberRole{db.RoleOwner, db.RoleAdmin}).Count(&n)
	return n > 0
}

// MemberRole returns the role of a user within an org, or an error if not a member.
func (s *OrgService) MemberRole(ctx context.Context, orgID, userID uuid.UUID) (db.MemberRole, error) {
	var m db.OrganizationMember
	err := s.db.WithContext(ctx).
		Where("organization_id = ? AND user_id = ?", orgID, userID).
		First(&m).Error
	return m.Role, err
}

// ---------------------------------------------------------------------------
// Invitations
// ---------------------------------------------------------------------------

type InvitationWithOrg struct {
	*db.OrgInvitation
	OrgName string
}

// CreateInvitation generates a single-use invite token for an email address.
// An org with SMTP settings has it emailed there, and it is not kept when that
// fails.
func (s *OrgService) CreateInvitation(ctx context.Context, orgID, inviterID uuid.UUID, email string, role db.MemberRole) (*db.OrgInvitation, error) {
	if err := checkPeopleLimit(ctx, s.db, s.limits, orgID, false); err != nil {
		return nil, err
	}
	emails, err := s.emailsInvitations(ctx, orgID)
	if err != nil {
		return nil, err
	}
	token, err := invitationToken()
	if err != nil {
		return nil, err
	}
	now := time.Now()
	inv := &db.OrgInvitation{
		OrgID:     orgID,
		Email:     email,
		Role:      role,
		Token:     token,
		InvitedBy: inviterID,
		ExpiresAt: now.Add(invitationTTL),
	}
	if emails {
		inv.EmailedAt = &now
	}
	if err := s.db.WithContext(ctx).Create(inv).Error; err != nil {
		return nil, err
	}
	if emails {
		if err := s.emailInvitation(ctx, inv); err != nil {
			s.db.WithContext(context.WithoutCancel(ctx)).Unscoped().Delete(inv)
			return nil, err
		}
	}
	return inv, nil
}

// GetInvitationByToken returns a valid (not expired, not accepted) invitation with its org preloaded.
func (s *OrgService) GetInvitationByToken(ctx context.Context, token string) (*InvitationWithOrg, error) {
	var inv db.OrgInvitation
	err := s.db.WithContext(ctx).
		Preload("Organization").
		Where("token = ? AND accepted_at IS NULL AND expires_at > NOW()", token).
		First(&inv).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errors.New("invitation not found or expired")
		}
		return nil, err
	}
	return &InvitationWithOrg{OrgInvitation: &inv, OrgName: inv.Organization.Name}, nil
}

// ErrInvitationAccountExists is an invitation accepted by creating an account
// for an address whose account can already sign in: that person signs in and
// joins.
var ErrInvitationAccountExists = errors.New("an account with this email already exists: sign in to join")

// ErrInvitationNotYours is a signed-in person joining through an invitation
// sent to another address.
var ErrInvitationNotYours = errors.New("this invitation was sent to another email address")

// accountTaken is an account someone uses, which accepting an invitation must
// never complete: it has a password, or it belongs to an organization, whose
// member signs in some other way, such as by a one-time link.
const accountTaken = "(password <> '' OR EXISTS (SELECT 1 FROM organization_members m WHERE m.user_id = users.id))"

// InvitationAccountExists says whether the invited address has an account
// someone uses, so the invitation page offers signing in rather than a new
// one. Accepting completes any other.
func (s *OrgService) InvitationAccountExists(ctx context.Context, email string) bool {
	var n int64
	s.db.WithContext(ctx).Model(&db.User{}).Where("LOWER(email) = LOWER(?) AND email <> '' AND "+accountTaken, email).Count(&n)
	return n > 0
}

// AcceptInvitation creates the user account and adds them to the org in a single transaction.
//
// An address may already have an account with no password, made for someone
// who never signed in to the console. Accepting completes that account: it
// gets the username and password, becomes an ordinary person's, and joins.
// It keeps its id, so whatever was already the account's stays with it.
func (s *OrgService) AcceptInvitation(ctx context.Context, token, username, password string) (*db.User, error) {
	inv, err := s.GetInvitationByToken(ctx, token)
	if err != nil {
		return nil, err
	}
	if s.InvitationAccountExists(ctx, inv.Email) {
		return nil, ErrInvitationAccountExists
	}

	hashed, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return nil, err
	}

	var user db.User
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var existing db.User
		if err := tx.Limit(1).Find(&existing, "LOWER(email) = LOWER(?) AND email <> ''", inv.Email).Error; err != nil {
			return err
		}
		var taken int64
		if err := tx.Model(&db.User{}).Where("id = ? AND "+accountTaken, existing.ID).Count(&taken).Error; err != nil {
			return err
		}
		switch {
		case taken > 0:
			return ErrInvitationAccountExists
		case existing.ID == uuid.Nil:
			user = db.User{
				Username: username,
				Email:    inv.Email,
				Password: string(hashed),
			}
			if err := tx.Create(&user).Error; err != nil {
				return err
			}
		case existing.Kind != db.UserAgent:
			if err := tx.Model(&existing).Updates(map[string]any{
				"username": username, "password": string(hashed), "kind": db.UserHuman,
			}).Error; err != nil {
				return err
			}
			user = existing
			user.Username, user.Kind = username, db.UserHuman
		default:
			return ErrInvitationAccountExists
		}
		if err := checkPeopleLimit(ctx, tx, s.limits, inv.OrgID, true); err != nil {
			return err
		}
		if err := tx.Create(&db.OrganizationMember{
			OrganizationID: inv.OrgID,
			UserID:         user.ID,
			Role:           inv.Role,
		}).Error; err != nil {
			return err
		}
		now := time.Now()
		return tx.Model(inv.OrgInvitation).Update("accepted_at", &now).Error
	})
	if err != nil {
		return nil, err
	}
	// Someone can sign in to this org who could not a moment ago. Whether that
	// was expected is the reader's to judge, which is why it is reported.
	if s.notif != nil {
		s.notif.Dispatch(ctx, inv.OrgID, "member.joined", NotificationData{
			Detail: fmt.Sprintf("%s joined as %s", user.Username, inv.Role),
			Link:   "/users/" + user.ID.String(),
		})
	}
	return &user, nil
}

// JoinInvitation is a person who already has an account accepting an
// invitation sent to their address: they join with its role. One who is
// already a member keeps the role they have.
func (s *OrgService) JoinInvitation(ctx context.Context, token string, userID uuid.UUID) error {
	inv, err := s.GetInvitationByToken(ctx, token)
	if err != nil {
		return err
	}
	var user db.User
	if err := s.db.WithContext(ctx).First(&user, "id = ?", userID).Error; err != nil {
		return err
	}
	if user.Email == "" || !strings.EqualFold(user.Email, inv.Email) {
		return ErrInvitationNotYours
	}
	joined := false
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var n int64
		if err := tx.Model(&db.OrganizationMember{}).Where("organization_id = ? AND user_id = ?", inv.OrgID, userID).Count(&n).Error; err != nil {
			return err
		}
		if n == 0 {
			if err := checkPeopleLimit(ctx, tx, s.limits, inv.OrgID, true); err != nil {
				return err
			}
			if err := tx.Create(&db.OrganizationMember{OrganizationID: inv.OrgID, UserID: userID, Role: inv.Role}).Error; err != nil {
				return err
			}
			joined = true
		}
		now := time.Now()
		return tx.Model(inv.OrgInvitation).Update("accepted_at", &now).Error
	})
	if err != nil {
		return err
	}
	if joined && s.notif != nil {
		s.notif.Dispatch(ctx, inv.OrgID, "member.joined", NotificationData{
			Detail: fmt.Sprintf("%s joined as %s", user.Username, inv.Role),
			Link:   "/users/" + user.ID.String(),
		})
	}
	return nil
}

// ListInvitations returns pending (not yet accepted, not expired) invitations for an org.
func (s *OrgService) ListInvitations(ctx context.Context, orgID uuid.UUID) ([]db.OrgInvitation, error) {
	var invs []db.OrgInvitation
	err := s.db.WithContext(ctx).
		Where("org_id = ? AND accepted_at IS NULL AND expires_at > NOW()", orgID).
		Order("created_at DESC").
		Find(&invs).Error
	return invs, err
}
