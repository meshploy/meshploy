package service_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	meshdb "github.com/meshploy/packages/db"
	"github.com/meshploy/packages/server/config"
	"github.com/meshploy/packages/server/service"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func joinOrg(t *testing.T, gdb *gorm.DB, orgID, userID uuid.UUID, role meshdb.MemberRole) {
	t.Helper()
	require.NoError(t, gdb.Create(&meshdb.OrganizationMember{OrganizationID: orgID, UserID: userID, Role: role}).Error)
}

// onMembershipQuery runs fn before each query of memberships read into a T,
// for the rest of the test.
func onMembershipQuery[T any](t *testing.T, gdb *gorm.DB, fn func(*gorm.DB)) {
	t.Helper()
	require.NoError(t, gdb.Callback().Query().Before("gorm:query").Register(t.Name(), func(q *gorm.DB) {
		if _, ok := q.Statement.Dest.(T); ok && q.Statement.Table == "organization_members" {
			fn(q)
		}
	}))
	t.Cleanup(func() { _ = gdb.Callback().Query().Remove(t.Name()) })
}

// Someone who lost their phone and their recovery codes is let back in by
// their organisation's owner, by an admin when they are a plain member, or by
// root on the gateway.
func TestResetTwoFactor(t *testing.T) {
	ctx := context.Background()
	gdb := newTestDB(t)
	svcs := newServices(gdb)
	host := service.NewHostAuthService(gdb, &config.Config{})
	org := meshdb.Organization{Name: "Home", Slug: "home"}
	require.NoError(t, gdb.Create(&org).Error)
	person := func(t *testing.T, name string, role meshdb.MemberRole) *totpPerson {
		p := newTOTPPerson(t, gdb, svcs, name)
		joinOrg(t, gdb, org.ID, p.ID, role)
		return p
	}
	owner := person(t, "owner", meshdb.RoleOwner)
	admin := person(t, "admin", meshdb.RoleAdmin)
	plain := person(t, "plain", meshdb.RoleMember)
	agent := &meshdb.User{Username: "bot", Kind: meshdb.UserAgent}
	require.NoError(t, gdb.Create(agent).Error)
	joinOrg(t, gdb, org.ID, agent.ID, meshdb.RoleAdmin)

	hook := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer hook.Close()
	require.NoError(t, gdb.Create(&meshdb.NotificationChannel{OrganizationID: org.ID, Name: "ops", Type: meshdb.NotificationWebhook,
		Config: meshdb.JSONObject{"url": hook.URL}, Events: meshdb.StringArray{"member.two_factor_reset"}, Enabled: true}).Error)
	lastNotice := func(t *testing.T) string {
		var d meshdb.NotificationDelivery
		require.NoError(t, gdb.Where("event = ?", "member.two_factor_reset").Order("created_at DESC").First(&d).Error)
		detail, _ := d.Data["detail"].(string)
		return detail
	}
	requireOff := func(t *testing.T, p *totpPerson, device string) {
		t.Helper()
		var user meshdb.User
		require.NoError(t, gdb.First(&user, "id = ?", p.ID).Error)
		require.False(t, user.TOTPEnabled)
		require.Empty(t, string(user.TOTPSecret))
		for _, row := range []any{&meshdb.RecoveryCode{}, &meshdb.TrustedDevice{}} {
			var n int64
			require.NoError(t, gdb.Model(row).Where("user_id = ?", p.ID).Count(&n).Error)
			require.Zero(t, n)
		}
		live, err := svcs.Sessions.List(ctx, p.ID, uuid.Nil)
		require.NoError(t, err)
		require.Empty(t, live)
		// The password alone signs them in, and is still asked for.
		require.False(t, p.login(totpPassword, device).TOTPRequired)
	}
	signedIn := func(t *testing.T, p *totpPerson) string {
		t.Helper()
		_, err := svcs.Auth.SignInAs(ctx, p.ID, service.Client{}, "s")
		require.NoError(t, err)
		device, err := svcs.Auth.TrustDevice(ctx, p.ID, "laptop")
		require.NoError(t, err)
		return device
	}

	t.Run("who may not", func(t *testing.T) {
		outsider := newTOTPPerson(t, gdb, svcs, "outsider")
		for name, tc := range map[string]struct {
			caller, target uuid.UUID
			want           error
		}{
			"a member":               {plain.ID, admin.ID, service.ErrResetNotAllowed},
			"an admin, an admin":     {admin.ID, person(t, "admin2", meshdb.RoleAdmin).ID, service.ErrResetNotAllowed},
			"an admin, the owner":    {admin.ID, owner.ID, service.ErrResetNotAllowed},
			"an agent":               {agent.ID, plain.ID, service.ErrResetNotAllowed},
			"someone outside":        {outsider.ID, plain.ID, service.ErrResetNotAllowed},
			"oneself":                {owner.ID, owner.ID, service.ErrResetOwn},
			"the owner, an outsider": {owner.ID, outsider.ID, gorm.ErrRecordNotFound},
			"the owner, with it off": {owner.ID, agent.ID, service.ErrTwoFactorOff},
		} {
			t.Run(name, func(t *testing.T) {
				require.ErrorIs(t, svcs.Auth.ResetMemberTOTP(ctx, org.ID, tc.caller, tc.target, totpPassword, "000000"), tc.want)
			})
		}
	})

	t.Run("not without the caller's password", func(t *testing.T) {
		code := owner.code(0)
		require.Error(t, svcs.Auth.ResetMemberTOTP(ctx, org.ID, owner.ID, plain.ID, "wrong", code))
		require.True(t, plain.login(totpPassword, "").TOTPRequired)
	})

	t.Run("not without the caller's authenticator code", func(t *testing.T) {
		for _, code := range []string{"abcdef", owner.codes[0], owner.used} {
			require.Error(t, svcs.Auth.ResetMemberTOTP(ctx, org.ID, owner.ID, plain.ID, totpPassword, code), code)
		}
		require.True(t, plain.login(totpPassword, "").TOTPRequired)
	})

	t.Run("not someone who is in another organisation", func(t *testing.T) {
		both := person(t, "both", meshdb.RoleMember)
		other := meshdb.Organization{Name: "Other", Slug: "other"}
		require.NoError(t, gdb.Create(&other).Error)
		joinOrg(t, gdb, other.ID, both.ID, meshdb.RoleMember)
		require.ErrorIs(t, svcs.Auth.ResetMemberTOTP(ctx, org.ID, owner.ID, both.ID, totpPassword, "000000"), service.ErrResetElsewhere)

		// Root on the gateway may.
		_, err := host.ResetTOTPFromHost(ctx, both.Email)
		require.NoError(t, err)
		requireOff(t, both, "")

		// Nor is it told whether they use two-factor, as the member list is not.
		require.ErrorIs(t, svcs.Auth.ResetMemberTOTP(ctx, org.ID, owner.ID, both.ID, totpPassword, "000000"), service.ErrResetElsewhere)
	})

	t.Run("an admin, a member", func(t *testing.T) {
		device := signedIn(t, plain)
		code := admin.code(0)
		require.NoError(t, svcs.Auth.ResetMemberTOTP(ctx, org.ID, admin.ID, plain.ID, totpPassword, code))
		requireOff(t, plain, device)
		require.Equal(t, "Two-factor sign-in of plain was turned off by admin", lastNotice(t))

		// The code they used does not work a second time.
		other := person(t, "other", meshdb.RoleMember)
		require.ErrorIs(t, svcs.Auth.ResetMemberTOTP(ctx, org.ID, admin.ID, other.ID, totpPassword, code), service.ErrCodeUsed)
	})

	t.Run("the CLI and assistants stay connected", func(t *testing.T) {
		p := person(t, "connected", meshdb.RoleMember)
		hash := func(token string) string { sum := sha256.Sum256([]byte(token)); return hex.EncodeToString(sum[:]) }
		require.NoError(t, gdb.Create(&meshdb.CLIToken{UserID: p.ID, Host: "laptop", TokenHash: hash("mcli-x"), TokenPrefix: "mcli-x"}).Error)
		client := meshdb.OAuthClient{ClientID: "assistant", RedirectURIs: "[]"}
		require.NoError(t, gdb.Create(&client).Error)
		grant := meshdb.OAuthGrant{OrganizationID: org.ID, ApprovedBy: p.ID, PrincipalID: p.ID, ClientRef: client.ID, ClientName: "assistant"}
		require.NoError(t, gdb.Create(&grant).Error)
		require.NoError(t, gdb.Create(&meshdb.OAuthToken{GrantID: grant.ID, Kind: "access", TokenHash: hash("moat-x"), ExpiresAt: time.Now().Add(time.Hour)}).Error)

		_, err := host.ResetTOTPFromHost(ctx, p.Email)
		require.NoError(t, err)
		requireOff(t, p, "")
		id, ok := svcs.CLILogins.ResolveToken(ctx, "mcli-x")
		require.True(t, ok)
		require.Equal(t, p.ID, id)
		id, ok = svcs.OAuth.ResolveToken(ctx, "moat-x")
		require.True(t, ok)
		require.Equal(t, p.ID, id)
	})

	// Closing the tab must not hide a reset that went through.
	t.Run("channels are told though the caller hangs up", func(t *testing.T) {
		p := person(t, "hushed", meshdb.RoleMember)
		caller := person(t, "hasty", meshdb.RoleAdmin)
		request, hangUp := context.WithCancel(ctx)
		defer hangUp()
		// The first query after two-factor is off reads whom to tell.
		onMembershipQuery[*[]uuid.UUID](t, gdb, func(*gorm.DB) { hangUp() })
		require.NoError(t, svcs.Auth.ResetMemberTOTP(request, org.ID, caller.ID, p.ID, totpPassword, caller.code(0)))
		require.Error(t, request.Err())
		require.Equal(t, "Two-factor sign-in of hushed was turned off by hasty", lastNotice(t))
	})

	t.Run("the owner, an admin", func(t *testing.T) {
		device := signedIn(t, admin)
		require.NoError(t, svcs.Auth.ResetMemberTOTP(ctx, org.ID, owner.ID, admin.ID, totpPassword, owner.code(1)))
		requireOff(t, admin, device)

		// Who does not use two-factor does not take it from others.
		other := person(t, "another", meshdb.RoleMember)
		require.ErrorIs(t, svcs.Auth.ResetMemberTOTP(ctx, org.ID, admin.ID, other.ID, totpPassword, "000000"), service.ErrResetNeedsOwn)
	})

	// Older versions let two accounts differ by letter case alone.
	t.Run("from the gateway, never a guess between two accounts", func(t *testing.T) {
		lower := person(t, "twin", meshdb.RoleMember)
		upper := person(t, "twin2", meshdb.RoleMember)
		require.NoError(t, gdb.Model(upper.User).Update("email", strings.Replace(lower.Email, "twin", "Twin", 1)).Error)
		_, err := host.ResetTOTPFromHost(ctx, strings.ToUpper(lower.Email))
		require.ErrorIs(t, err, service.ErrSeveralPeople)
		require.True(t, lower.login(totpPassword, "").TOTPRequired)

		name, err := host.ResetTOTPFromHost(ctx, strings.Replace(lower.Email, "twin", "Twin", 1))
		require.NoError(t, err)
		require.Equal(t, "twin2", name)
		require.True(t, lower.login(totpPassword, "").TOTPRequired)
	})

	t.Run("the owner, from the gateway", func(t *testing.T) {
		device := signedIn(t, owner)
		_, err := host.ResetTOTPFromHost(ctx, "nobody@example.com")
		require.ErrorIs(t, err, service.ErrNoSuchPerson)
		name, err := host.ResetTOTPFromHost(ctx, " "+strings.ToUpper(owner.Email)+" ")
		require.NoError(t, err)
		require.Equal(t, "owner", name)
		requireOff(t, owner, device)
		require.Equal(t, "Two-factor sign-in of owner was turned off from the gateway's command line", lastNotice(t))
		_, err = host.ResetTOTPFromHost(ctx, owner.Email)
		require.ErrorIs(t, err, service.ErrTwoFactorOff)
	})
}

// Whether someone is in another organisation has to be known before an admin
// acts on them: a failed read refuses.
func TestAdminActsOnNoOneWhenMembershipsCannotBeRead(t *testing.T) {
	ctx := context.Background()
	gdb := newTestDB(t)
	svcs := newServices(gdb)
	org := meshdb.Organization{Name: "Home", Slug: "home"}
	require.NoError(t, gdb.Create(&org).Error)
	p := newTOTPPerson(t, gdb, svcs, "lea")
	joinOrg(t, gdb, org.ID, p.ID, meshdb.RoleMember)
	sid, err := svcs.Sessions.Start(ctx, p.ID, service.Client{})
	require.NoError(t, err)
	tok := meshdb.CLIToken{UserID: p.ID, Host: "laptop", TokenHash: "h", TokenPrefix: "mcli-x"}
	require.NoError(t, gdb.Create(&tok).Error)

	down := errors.New("database down")
	onMembershipQuery[*int64](t, gdb, func(q *gorm.DB) { _ = q.AddError(down) })
	require.ErrorIs(t, svcs.Sessions.RevokeInOrg(ctx, org.ID, sid), down)
	require.ErrorIs(t, svcs.CLILogins.RevokeInOrg(ctx, org.ID, tok.ID), down)
	require.True(t, svcs.Sessions.Resolve(ctx, sid, p.ID))
	require.NoError(t, gdb.First(&tok, "id = ? AND revoked_at IS NULL", tok.ID).Error)
}
