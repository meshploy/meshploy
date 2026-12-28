package service_test

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	meshdb "github.com/meshploy/packages/db"
	"github.com/meshploy/packages/server/service"
	"github.com/pquerna/otp/totp"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

const totpPassword = "password123"

// totpPerson is someone with two-factor on. Each has an allowance of tries of
// their own.
type totpPerson struct {
	*meshdb.User
	t      *testing.T
	svcs   *service.Services
	secret string
	codes  []string
	used   string // the authenticator's code that turned it on
}

func newTOTPPerson(t *testing.T, gdb *gorm.DB, svcs *service.Services, name string) *totpPerson {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte(totpPassword), bcrypt.MinCost)
	require.NoError(t, err)
	// Tries are counted by address for the whole process, so a test run twice
	// needs another.
	user := &meshdb.User{Username: name, Email: name + "-" + uuid.NewString()[:8] + "@example.com", Password: string(hash)}
	require.NoError(t, gdb.Create(user).Error)
	p := &totpPerson{User: user, t: t, svcs: svcs}
	p.enroll()
	return p
}

// enroll turns two-factor on with the code before the current one, leaving
// the current and the next to the test.
func (p *totpPerson) enroll() {
	p.t.Helper()
	ctx := context.Background()
	_, secret, err := p.svcs.Auth.SetupTOTP(ctx, p.ID, totpPassword, "Meshploy")
	require.NoError(p.t, err)
	p.secret = secret
	// A step beginning now would make that code two steps old, and refused.
	if left := 30*time.Second - time.Duration(time.Now().UnixNano())%(30*time.Second); left < 2*time.Second {
		time.Sleep(left)
	}
	p.used = p.code(-1)
	p.codes, err = p.svcs.Auth.VerifyAndEnableTOTP(ctx, p.ID, p.used)
	require.NoError(p.t, err)
}

// code is the authenticator's code, steps of 30 seconds from now.
func (p *totpPerson) code(steps int) string {
	p.t.Helper()
	code, err := totp.GenerateCode(p.secret, time.Now().Add(time.Duration(steps)*30*time.Second))
	require.NoError(p.t, err)
	return code
}

func (p *totpPerson) login(password, device string) service.LoginResult {
	p.t.Helper()
	res, err := p.svcs.Auth.Login(context.Background(), service.LoginInput{Email: p.Email, Password: password, DeviceToken: device}, "s")
	require.NoError(p.t, err)
	return res
}

func TestTwoFactor(t *testing.T) {
	ctx := context.Background()
	gdb := newTestDB(t)
	svcs := newServices(gdb)

	t.Run("a code works once, and none before it after", func(t *testing.T) {
		p := newTOTPPerson(t, gdb, svcs, "replay")
		mfa := p.login(totpPassword, "").MFAToken
		used, earlier := p.code(1), p.code(0)
		_, err := svcs.Auth.CompleteTOTPLogin(ctx, mfa, used, "s", false, service.Client{})
		require.NoError(t, err)
		_, err = svcs.Auth.CompleteTOTPLogin(ctx, mfa, used, "s", false, service.Client{})
		require.ErrorIs(t, err, service.ErrCodeUsed)
		_, err = svcs.Auth.CompleteTOTPLogin(ctx, mfa, earlier, "s", false, service.Client{})
		require.ErrorIs(t, err, service.ErrCodeUsed)
	})

	t.Run("a recovery code works once, however many try it together", func(t *testing.T) {
		p := newTOTPPerson(t, gdb, svcs, "race")
		mfa := p.login(totpPassword, "").MFAToken
		var signedIn atomic.Int32
		var wg sync.WaitGroup
		for range 4 {
			wg.Go(func() {
				if _, err := svcs.Auth.CompleteRecoveryLogin(ctx, mfa, p.codes[0], "s", service.Client{}); err == nil {
					signedIn.Add(1)
				}
			})
		}
		wg.Wait()
		require.EqualValues(t, 1, signedIn.Load())
	})

	t.Run("recovery codes carry 80 bits", func(t *testing.T) {
		p := newTOTPPerson(t, gdb, svcs, "length")
		require.Len(t, p.codes, 8)
		require.Len(t, strings.ReplaceAll(p.codes[0], "-", ""), 20)
	})

	trusted := func(t *testing.T, p *totpPerson) string {
		t.Helper()
		res, err := svcs.Auth.CompleteTOTPLogin(ctx, p.login(totpPassword, "").MFAToken, p.code(0), "s", true, service.Client{})
		require.NoError(t, err)
		require.False(t, p.login(totpPassword, res.DeviceToken).TOTPRequired, "a trusted device skips the code")
		return res.DeviceToken
	}

	t.Run("a new password forgets trusted devices", func(t *testing.T) {
		p := newTOTPPerson(t, gdb, svcs, "device-password")
		device := trusted(t, p)
		require.NoError(t, svcs.Auth.ChangePassword(ctx, p.ID, totpPassword, "password456", uuid.Nil))
		require.True(t, p.login("password456", device).TOTPRequired)
	})

	t.Run("a new password ends a sign-in begun with the old one", func(t *testing.T) {
		p := newTOTPPerson(t, gdb, svcs, "pending")
		pending := p.login(totpPassword, "").MFAToken
		require.NoError(t, svcs.Auth.ChangePassword(ctx, p.ID, totpPassword, "password456", uuid.Nil))
		_, err := svcs.Auth.CompleteTOTPLogin(ctx, pending, p.code(0), "s", true, service.Client{})
		require.Error(t, err)
		_, err = svcs.Auth.CompleteRecoveryLogin(ctx, pending, p.codes[0], "s", service.Client{})
		require.Error(t, err)

		// Neither code was spent on it.
		fresh := p.login("password456", "").MFAToken
		_, err = svcs.Auth.CompleteTOTPLogin(ctx, fresh, p.code(0), "s", false, service.Client{})
		require.NoError(t, err)
		_, err = svcs.Auth.CompleteRecoveryLogin(ctx, fresh, p.codes[0], "s", service.Client{})
		require.NoError(t, err)
	})

	t.Run("nothing changes when the other sessions cannot be ended", func(t *testing.T) {
		p := newTOTPPerson(t, gdb, svcs, "sessions")
		_, err := svcs.Sessions.Start(ctx, p.ID, service.Client{})
		require.NoError(t, err)
		require.NoError(t, gdb.Exec("ALTER TABLE console_sessions ADD CONSTRAINT no_revoke CHECK (revoked_at IS NULL) NOT VALID").Error)
		t.Cleanup(func() { gdb.Exec("ALTER TABLE console_sessions DROP CONSTRAINT no_revoke") })

		require.Error(t, svcs.Auth.ChangePassword(ctx, p.ID, totpPassword, "password456", uuid.Nil))
		require.Error(t, svcs.Auth.DisableTOTP(ctx, p.ID, p.code(0), uuid.Nil))
		require.True(t, p.login(totpPassword, "").TOTPRequired, "the old password and two-factor both still stand")
	})

	t.Run("two-factor off and on again forgets trusted devices", func(t *testing.T) {
		p := newTOTPPerson(t, gdb, svcs, "device-off")
		device := trusted(t, p)
		require.NoError(t, svcs.Auth.DisableTOTP(ctx, p.ID, p.code(1), uuid.Nil))
		p.enroll()
		require.True(t, p.login(totpPassword, device).TOTPRequired)
	})

	t.Run("trusted devices are forgotten on request, one person's only", func(t *testing.T) {
		p := newTOTPPerson(t, gdb, svcs, "device-forget")
		other := newTOTPPerson(t, gdb, svcs, "device-other")
		device, kept := trusted(t, p), trusted(t, other)
		require.NoError(t, svcs.Auth.ForgetTrustedDevices(ctx, p.ID))
		require.True(t, p.login(totpPassword, device).TOTPRequired)
		require.False(t, other.login(totpPassword, kept).TOTPRequired)
	})

	t.Run("a recovery code turns two-factor off", func(t *testing.T) {
		p := newTOTPPerson(t, gdb, svcs, "lost-phone")
		require.NoError(t, svcs.Auth.DisableTOTP(ctx, p.ID, p.codes[0], uuid.Nil))
		require.NotEmpty(t, p.login(totpPassword, "").Token)
	})

	t.Run("a session alone cannot set two-factor up", func(t *testing.T) {
		p := newTOTPPerson(t, gdb, svcs, "setup")
		require.NoError(t, svcs.Auth.DisableTOTP(ctx, p.ID, p.code(0), uuid.Nil))
		_, _, err := svcs.Auth.SetupTOTP(ctx, p.ID, "wrong", "Meshploy")
		require.Error(t, err)
	})

	t.Run("an account with no password is told so, at no cost in tries", func(t *testing.T) {
		user := &meshdb.User{Username: "by-link", Email: "by-link@example.com"}
		require.NoError(t, gdb.Create(user).Error)
		for range 20 {
			_, _, err := svcs.Auth.SetupTOTP(ctx, user.ID, "anything", "Meshploy")
			require.ErrorIs(t, err, service.ErrNoPassword)
		}
	})

	t.Run("enabling twice is refused", func(t *testing.T) {
		p := newTOTPPerson(t, gdb, svcs, "twice")
		_, err := svcs.Auth.VerifyAndEnableTOTP(ctx, p.ID, p.code(0))
		require.Error(t, err)
	})

	// With a session in hand, the code and the password are still not to be
	// guessed.
	limited := func(t *testing.T, try func() error) {
		t.Helper()
		for range 20 {
			if err := try(); err == service.ErrTooManyAttempts {
				return
			}
		}
		t.Fatal("twenty wrong tries and never refused as too many")
	}
	t.Run("guesses at turning it off are limited", func(t *testing.T) {
		p := newTOTPPerson(t, gdb, svcs, "guess-off")
		limited(t, func() error { return svcs.Auth.DisableTOTP(ctx, p.ID, "abcdef", uuid.Nil) })
	})
	t.Run("guesses at turning it on are limited", func(t *testing.T) {
		p := newTOTPPerson(t, gdb, svcs, "guess-on")
		require.NoError(t, svcs.Auth.DisableTOTP(ctx, p.ID, p.code(0), uuid.Nil))
		_, _, err := svcs.Auth.SetupTOTP(ctx, p.ID, totpPassword, "Meshploy")
		require.NoError(t, err)
		limited(t, func() error { _, err := svcs.Auth.VerifyAndEnableTOTP(ctx, p.ID, "abcdef"); return err })
	})
	t.Run("guesses from a session leave signing in its own tries", func(t *testing.T) {
		p := newTOTPPerson(t, gdb, svcs, "guess-apart")
		limited(t, func() error { return svcs.Auth.DisableTOTP(ctx, p.ID, "abcdef", uuid.Nil) })
		limited(t, func() error { return svcs.Auth.ChangePassword(ctx, p.ID, "wrong", "password456", uuid.Nil) })
		_, err := svcs.Auth.CompleteTOTPLogin(ctx, p.login(totpPassword, "").MFAToken, p.code(0), "s", false, service.Client{})
		require.NoError(t, err)
	})
	t.Run("guesses at new recovery codes are limited", func(t *testing.T) {
		p := newTOTPPerson(t, gdb, svcs, "guess-regenerate")
		limited(t, func() error { _, err := svcs.Auth.RegenerateRecoveryCodes(ctx, p.ID, "abcdef"); return err })
	})
	t.Run("guesses at the current password are limited", func(t *testing.T) {
		p := newTOTPPerson(t, gdb, svcs, "guess-password")
		limited(t, func() error { return svcs.Auth.ChangePassword(ctx, p.ID, "wrong", "password456", uuid.Nil) })
	})
}
