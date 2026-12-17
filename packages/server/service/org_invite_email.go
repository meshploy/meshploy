package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/mail"
	"time"

	"github.com/google/uuid"
	"github.com/meshploy/packages/db"
	"gorm.io/gorm"
)

// Emailing invitations. Whoever opens an invitation's link becomes the person
// it names, so once it can be emailed to them it is shown to nobody else, the
// inviter included.

const (
	invitationTTL = 7 * 24 * time.Hour
	// invitationGap is how long to wait before emailing one again.
	invitationGap = time.Minute
)

var (
	ErrInvitationNotSent  = errors.New("the invitation could not be emailed: check the workspace's email settings under Integrations, Email")
	ErrInvitationJustSent = errors.New("this invitation was emailed a moment ago: wait a minute before sending it again")
	ErrInvitationAddress  = errors.New("that is not an email address an invitation can be sent to")
	ErrInvitationNotFound = errors.New("invitation not found or expired")
)

func invitationToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate token: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// emailsInvitations is whether the org has SMTP settings to send with. A
// failed read is an error, never "no": the link would be shown instead.
func (s *OrgService) emailsInvitations(ctx context.Context, orgID uuid.UUID) (bool, error) {
	if s.email == nil || s.notif == nil {
		return false, nil
	}
	cfg, err := s.email.Get(ctx, orgID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	return err == nil && cfg.Host != "", err
}

// SendInvitation emails a pending invitation again, or for the first time when
// it was made as a link, and it works for another seven days. One made as a
// link gets a new one, since whoever made it has seen the first.
func (s *OrgService) SendInvitation(ctx context.Context, orgID, id uuid.UUID) error {
	emails, err := s.emailsInvitations(ctx, orgID)
	if err != nil {
		return err
	}
	if !emails {
		return ErrNoEmailConfig
	}
	q := s.db.WithContext(ctx)
	var inv db.OrgInvitation
	err = q.First(&inv, "id = ? AND org_id = ? AND accepted_at IS NULL AND expires_at > NOW()", id, orgID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrInvitationNotFound
	} else if err != nil {
		return err
	}
	before := map[string]any{"token": inv.Token, "emailed_at": inv.EmailedAt, "expires_at": inv.ExpiresAt}
	now := time.Now()
	if inv.EmailedAt == nil {
		if inv.Token, err = invitationToken(); err != nil {
			return err
		}
	}
	// Taken in one update, so two at once send one email.
	res := q.Model(&db.OrgInvitation{}).
		Where("id = ? AND accepted_at IS NULL AND (emailed_at IS NULL OR emailed_at < ?)", id, now.Add(-invitationGap)).
		Updates(map[string]any{"token": inv.Token, "emailed_at": now, "expires_at": now.Add(invitationTTL)})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrInvitationJustSent
	}
	if err := s.emailInvitation(ctx, &inv); err != nil {
		s.db.WithContext(context.WithoutCancel(ctx)).Model(&db.OrgInvitation{}).Where("id = ?", id).Updates(before)
		return err
	}
	return nil
}

func (s *OrgService) emailInvitation(ctx context.Context, inv *db.OrgInvitation) error {
	// The address goes into the message's headers as it is.
	if a, err := mail.ParseAddress(inv.Email); err != nil || a.Address != inv.Email {
		return ErrInvitationAddress
	}
	base := s.notif.consoleBase()
	if base == "" {
		return fmt.Errorf("%w (the console has no public address to link to)", ErrInvitationNotSent)
	}
	q := s.db.WithContext(ctx)
	var org db.Organization
	if err := q.First(&org, "id = ?", inv.OrgID).Error; err != nil {
		return err
	}
	var inviter db.User
	if err := q.First(&inviter, "id = ?", inv.InvitedBy).Error; err != nil {
		return err
	}
	role := "a member"
	if inv.Role == db.RoleAdmin {
		role = "an admin"
	}
	if err := s.email.Send(ctx, inv.OrgID, inv.Email, Email{
		Subject: inviter.Username + " invited you to " + org.Name,
		Heading: "You are invited to " + org.Name,
		Body:    inviter.Username + " invited you to join " + org.Name + " as " + role + ". Accept to create your account, or to join with the one you have.",
		Button:  "Accept the invitation",
		Link:    base + "/register?token=" + inv.Token,
		Paste:   true,
		Note:    "The link works once, for 7 days.",
		After:   "If you did not expect this, ignore this email. Nothing happens unless the link is used.",
	}); err != nil {
		return fmt.Errorf("%w (%s)", ErrInvitationNotSent, deliveryError(err))
	}
	return nil
}
