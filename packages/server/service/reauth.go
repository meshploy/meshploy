package service

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/meshploy/packages/db"
	"gorm.io/gorm"
)

// ReauthWindow is how long a sign-in, or a person's confirming it is them, is
// good for the actions that ask again. The CLI (confirmedFor), the console
// (CONFIRMED_FOR), the help and the API's README say it too.
const ReauthWindow = 15 * time.Minute

// confirmation is where a confirmation is recorded, the console session sid
// or the CLI token cliToken when sid is nil, and the column of its last one: a
// session's sign-in counts, not a CLI login's approval, which comes from a
// session that may be long past its sign-in.
func (s *AuthService) confirmation(ctx context.Context, sid uuid.UUID, cliToken string) (*gorm.DB, string) {
	if sid == uuid.Nil {
		return s.db.WithContext(ctx).Model(&db.CLIToken{}).Where("token_hash = ?", hashToken(cliToken)), "reauth_at"
	}
	return s.db.WithContext(ctx).Model(&db.ConsoleSession{}).Where("id = ?", sid), "COALESCE(reauth_at, created_at)"
}

// Confirmed says whether the person behind sid, or cliToken when sid is nil,
// confirmed it was them within ReauthWindow.
func (s *AuthService) Confirmed(ctx context.Context, sid uuid.UUID, cliToken string) bool {
	q, last := s.confirmation(ctx, sid, cliToken)
	var n int64
	q.Where(last+" > ?", time.Now().Add(-ReauthWindow)).Count(&n)
	return n > 0
}

// IsAppSession says whether sid was opened by an app acting for its person
// (SignInForApp), which cannot confirm it is them.
func (s *AuthService) IsAppSession(ctx context.Context, sid uuid.UUID) bool {
	var n int64
	s.db.WithContext(ctx).Model(&db.ConsoleSession{}).Where("id = ? AND reauth_at = ?", sid, appSessionReauthAt).Count(&n)
	return n > 0
}

// Reauth records that the person behind sid, or behind cliToken when sid is
// nil, confirmed it was them: with a code from their authenticator app when
// they use two-factor, else with their password.
func (s *AuthService) Reauth(ctx context.Context, userID, sid uuid.UUID, cliToken, password, code string) error {
	var user db.User
	if err := s.db.WithContext(ctx).First(&user, "id = ?", userID).Error; err != nil {
		return err
	}
	var err error
	switch {
	case user.TOTPEnabled && code == "":
		err = errors.New("enter a code from your authenticator app")
	case user.TOTPEnabled && !sessionCodeAttempts.Allow(userID.String()):
		err = ErrTooManyAttempts
	case user.TOTPEnabled:
		err = s.useTOTPCode(ctx, &user, code)
	case user.Password == "" && sid == uuid.Nil:
		err = errors.New("your account signs in by link, with nothing to type here: do this in the console, opened from your link")
	case user.Password == "":
		err = errors.New("your account signs in by link, with nothing to type here: open the console again from your link, then try again")
	default:
		err = checkPassword(&user, password)
	}
	if err != nil {
		return err
	}
	q, _ := s.confirmation(ctx, sid, cliToken)
	return q.Where("user_id = ?", userID).Update("reauth_at", time.Now()).Error
}
