package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/meshploy/packages/db"
	"github.com/meshploy/packages/server/config"
	"gorm.io/gorm"
)

// Turning off someone else's two-factor sign-in, for who lost their phone and
// their recovery codes. Only the second factor goes: their password is still
// asked for, and nobody sees or changes it.

var (
	ErrResetNotAllowed = errors.New("only the owner may reset an admin's two-factor sign-in, and only the owner or an admin a member's")
	ErrResetOwn        = errors.New("turn your own two-factor sign-in off on your Account page")
	ErrResetNeedsOwn   = errors.New("turn on two-factor sign-in for your own account first: resetting someone else's asks for your code")
	ErrResetElsewhere  = errors.New("this person also belongs to another organisation, where they sign in too, so it can only be reset on the gateway, with `sudo meshploy reset-2fa`")
	ErrTwoFactorOff    = errors.New("two-factor sign-in is not on for this person")
	ErrNoSuchPerson    = errors.New("no one here signs in with that address")
	ErrSeveralPeople   = errors.New("several accounts have this address, in different letter case: type it exactly as their page under Users shows it")
)

// ResetMemberTOTP is an organisation's owner turning off anyone else's
// two-factor, or an admin a plain member's. It takes the caller's own password
// and authenticator code (not a recovery code), so a stolen session is not
// enough, and whoever does not use two-factor cannot take it from others.
func (s *AuthService) ResetMemberTOTP(ctx context.Context, orgID, callerID, targetID uuid.UUID, password, code string) error {
	q := s.db.WithContext(ctx)
	member := func(userID uuid.UUID) (m db.OrganizationMember, err error) {
		err = q.Preload("User").First(&m, "organization_id = ? AND user_id = ?", orgID, userID).Error
		return m, err
	}
	caller, err := member(callerID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrResetNotAllowed
	} else if err != nil {
		return err
	}
	if caller.User.Kind == db.UserAgent || (caller.Role != db.RoleOwner && caller.Role != db.RoleAdmin) {
		return ErrResetNotAllowed
	}
	if callerID == targetID {
		return ErrResetOwn
	}
	if !caller.User.TOTPEnabled {
		return ErrResetNeedsOwn
	}
	target, err := member(targetID)
	if err != nil {
		return err
	}
	if caller.Role != db.RoleOwner && target.Role != db.RoleMember {
		return ErrResetNotAllowed
	}
	// Before whether they use two-factor, which is not told of them here.
	var elsewhere int64
	if err := q.Model(&db.OrganizationMember{}).Where("user_id = ? AND organization_id <> ?", targetID, orgID).Count(&elsewhere).Error; err != nil {
		return err
	}
	if elsewhere > 0 {
		return ErrResetElsewhere
	}
	if !target.User.TOTPEnabled {
		return ErrTwoFactorOff
	}
	if err := checkPassword(&caller.User, password); err != nil {
		return err
	}
	// Last, so a refusal for any other reason does not use the code up.
	if !sessionCodeAttempts.Allow(callerID.String()) {
		return ErrTooManyAttempts
	}
	if err := s.useTOTPCode(ctx, &caller.User, code); err != nil {
		return err
	}
	return s.resetTOTP(ctx, &target.User, "by "+caller.User.Username)
}

// NewHostAuthService is the AuthService of a command run on the gateway, in a
// process of its own beside the API (server.Main). It holds what a reset needs
// rather than every service and their background work.
func NewHostAuthService(conn *gorm.DB, c *config.Config) *AuthService {
	return &AuthService{db: conn, sessions: &ConsoleSessionService{db: conn}, notif: &NotificationService{
		db: conn, consoleURL: c.FrontendURL,
		domains: &DomainService{db: conn, installDomain: c.Domain, fixed: c.PlatformURLs},
	}}
}

// ResetTOTPFromHost is root on the gateway turning off the two-factor of
// whoever signs in with email, the owner included, and returns their name.
func (s *AuthService) ResetTOTPFromHost(ctx context.Context, email string) (string, error) {
	email = strings.TrimSpace(email)
	var found []db.User
	if err := s.db.WithContext(ctx).Where("LOWER(email) = LOWER(?) AND kind = ?", email, db.UserHuman).Find(&found).Error; err != nil {
		return "", err
	}
	if len(found) == 0 {
		return "", ErrNoSuchPerson
	}
	user := found[0]
	if len(found) > 1 {
		i := slices.IndexFunc(found, func(u db.User) bool { return u.Email == email })
		if i < 0 {
			return "", ErrSeveralPeople
		}
		user = found[i]
	}
	if !user.TOTPEnabled {
		return "", ErrTwoFactorOff
	}
	return user.Username, s.resetTOTP(ctx, &user, "from the gateway's command line")
}

// resetTOTP turns user's two-factor off, signs them out of the console
// everywhere, and tells their organisations who did it.
func (s *AuthService) resetTOTP(ctx context.Context, user *db.User, how string) error {
	if err := s.clearTOTP(ctx, user.ID, uuid.Nil); err != nil {
		return err
	}
	if s.notif == nil {
		return nil
	}
	// It is done: a caller who hangs up now does not keep it from being told.
	ctx = context.WithoutCancel(ctx)
	var orgs []uuid.UUID
	if err := s.db.WithContext(ctx).Model(&db.OrganizationMember{}).Where("user_id = ?", user.ID).Pluck("organization_id", &orgs).Error; err != nil {
		return fmt.Errorf("two-factor is off, but no one was told: %w", err)
	}
	for _, orgID := range orgs {
		s.notif.Dispatch(ctx, orgID, "member.two_factor_reset", NotificationData{
			Detail: fmt.Sprintf("Two-factor sign-in of %s was turned off %s", user.Username, how),
			Link:   "/users/" + user.ID.String(),
		})
	}
	return nil
}
