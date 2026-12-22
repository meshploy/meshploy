package service_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	meshdb "github.com/meshploy/packages/db"
	"github.com/meshploy/packages/server/service"
	"github.com/stretchr/testify/require"
)

// A console sign-in counts as confirmed for a while; a CLI login only once
// confirmed through it, since it is approved from a session of any age.
func TestConfirmingItIsYou(t *testing.T) {
	ctx := context.Background()
	svcs, _, owner, gdb := setupAgentFixture(t)

	session := func(ago time.Duration) uuid.UUID {
		row := meshdb.ConsoleSession{UserID: owner, LastSeenAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour)}
		row.ID = uuid.New()
		row.CreatedAt = time.Now().Add(-ago)
		require.NoError(t, gdb.Create(&row).Error)
		return row.ID
	}
	require.True(t, svcs.Auth.Confirmed(ctx, session(time.Minute), ""), "a sign-in a minute ago")
	old := session(time.Hour)
	require.False(t, svcs.Auth.Confirmed(ctx, old, ""), "a sign-in an hour ago")
	require.Error(t, svcs.Auth.Reauth(ctx, owner, old, "", "wrong", ""))
	require.False(t, svcs.Auth.Confirmed(ctx, old, ""), "after a wrong password")
	elsewhere := session(time.Hour)
	require.NoError(t, svcs.Auth.Reauth(ctx, owner, old, "", "password123", ""))
	require.True(t, svcs.Auth.Confirmed(ctx, old, ""), "after the password")
	require.False(t, svcs.Auth.Confirmed(ctx, elsewhere, ""), "the same person's other session")

	cliToken := func() string {
		start, err := svcs.CLILogins.Start(ctx, "laptop", "")
		require.NoError(t, err)
		require.NoError(t, svcs.CLILogins.Decide(ctx, start.UserCode, owner, true))
		poll, err := svcs.CLILogins.Poll(ctx, start.DeviceCode)
		require.NoError(t, err)
		return poll.Token
	}
	laptop, desktop := cliToken(), cliToken()
	require.False(t, svcs.Auth.Confirmed(ctx, uuid.Nil, laptop), "a CLI login just approved")
	require.NoError(t, svcs.Auth.Reauth(ctx, owner, uuid.Nil, laptop, "password123", ""))
	require.True(t, svcs.Auth.Confirmed(ctx, uuid.Nil, laptop), "a CLI login confirmed")
	require.False(t, svcs.Auth.Confirmed(ctx, uuid.Nil, desktop), "the same person's other CLI login")
	require.False(t, svcs.Auth.Confirmed(ctx, elsewhere, ""), "a session, once a CLI login is confirmed")
}

// Only an agent allowed does what asks to confirm.
func TestAnAgentMayConfirmOnlyOnceAllowed(t *testing.T) {
	ctx := context.Background()
	svcs, org, owner, _ := setupAgentFixture(t)
	agent, _, err := svcs.Agents.CreateAgent(ctx, org, "deploy-bot", meshdb.RoleMember, "ci", nil, owner)
	require.NoError(t, err)

	require.False(t, svcs.Agents.MayConfirm(ctx, agent.ID))
	require.NoError(t, svcs.Agents.SetMayConfirm(ctx, org, agent.ID, true))
	require.True(t, svcs.Agents.MayConfirm(ctx, agent.ID))
	require.False(t, svcs.Agents.MayConfirm(ctx, owner), "a person is no agent")
}

// A sign-in link is its person opening the console, so it counts as having
// confirmed; a session opened for a linked app is no one's proof of anything.
func TestAnAppsSessionIsNotConfirmed(t *testing.T) {
	ctx := context.Background()
	svcs, _, owner, gdb := setupAgentFixture(t)
	newest := func() uuid.UUID {
		var s meshdb.ConsoleSession
		require.NoError(t, gdb.Where("user_id = ?", owner).Order("created_at DESC").First(&s).Error)
		return s.ID
	}
	_, err := svcs.Auth.SignInAs(ctx, owner, service.Client{UserAgent: "link"}, "secret")
	require.NoError(t, err)
	require.True(t, svcs.Auth.Confirmed(ctx, newest(), ""), "a sign-in link")
	_, err = svcs.Auth.SignInForApp(ctx, owner, service.Client{UserAgent: "app"}, "secret")
	require.NoError(t, err)
	require.False(t, svcs.Auth.Confirmed(ctx, newest(), ""), "an app's session")
}
