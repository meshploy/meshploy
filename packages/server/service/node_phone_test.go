package service_test

import (
	"context"
	"testing"
	"time"

	meshdb "github.com/meshploy/packages/db"
	"github.com/meshploy/packages/server/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An admin allows a person one phone; the phone joins as theirs when they sign
// in with the key its Tailscale app opened the console with.
func TestAPhoneJoinsAsThePersonItWasAllowedFor(t *testing.T) {
	ctx := context.Background()
	e := setupRemoval(t)
	const first, second = "Y31sIwpBotwFnTgVwXRzcgE7", "sWqEwJNymfBxRgp2zalqjyTB"
	e.hs.set(func(f *fakeHeadscale) { f.waiting = map[string]string{first: "100.64.0.5", second: "100.64.0.6"} })
	person := func(name string, member bool) meshdb.User {
		u := meshdb.User{Username: name, Email: name + "@example.com", Kind: meshdb.UserHuman}
		require.NoError(t, e.db.Create(&u).Error)
		if member {
			_, err := e.svcs.Orgs.AddMember(ctx, e.org.ID, service.AddMemberInput{Email: u.Email, Role: meshdb.RoleMember})
			require.NoError(t, err)
		}
		return u
	}
	paul, ravi, outsider := person("Paul B", true), person("ravi", true), person("sam", false)

	_, err := e.svcs.Nodes.AllowPhone(ctx, e.org.ID, outsider.ID)
	require.ErrorIs(t, err, service.ErrOwnerNotMember)
	until, err := e.svcs.Nodes.AllowPhone(ctx, e.org.ID, paul.ID)
	require.NoError(t, err)
	_, err = e.svcs.Nodes.AllowPhone(ctx, e.org.ID, paul.ID)
	require.NoError(t, err, "allowing again extends the same leave")
	assert.WithinDuration(t, time.Now().Add(24*time.Hour), until, time.Minute)

	_, err = e.svcs.Nodes.JoinPhone(ctx, ravi.ID, first, "")
	require.ErrorIs(t, err, service.ErrPhoneNotAllowed, "the allowance is Paul's alone")
	_, err = e.svcs.Nodes.JoinPhone(ctx, paul.ID, "AAAAAAAAAAAAAAAAAAAAAAAA", "")
	require.ErrorIs(t, err, service.ErrPhoneKey, "a key Headscale forgot")

	node, err := e.svcs.Nodes.JoinPhone(ctx, paul.ID, first, "")
	require.NoError(t, err, "a refused key spends nothing")
	assert.Equal(t, "paul-b-phone", node.Name)
	assert.Equal(t, "100.64.0.5", node.TailscaleIP)
	stored, _ := e.exists(t, node.ID)
	assert.Equal(t, meshdb.NodeOSPhone, stored.OS)
	assert.Equal(t, meshdb.MeshRoleMesh, stored.MeshRole)
	assert.Equal(t, "peer-100.64.0.5", stored.HeadscaleID)
	require.NotNil(t, stored.OwnerID)
	assert.Equal(t, paul.ID, *stored.OwnerID)
	e.hs.set(func(f *fakeHeadscale) { assert.Equal(t, "paul-b-phone", f.renamed["peer-100.64.0.5"]) })

	_, err = e.svcs.Nodes.JoinPhone(ctx, paul.ID, second, "")
	require.ErrorIs(t, err, service.ErrPhoneNotAllowed, "one allowance, one phone")

	// Signing in again on the same phone keeps its node, and a second phone
	// gets a name of its own.
	_, err = e.svcs.Nodes.AllowPhone(ctx, e.org.ID, paul.ID)
	require.NoError(t, err)
	e.hs.set(func(f *fakeHeadscale) { f.renamed["peer-100.64.0.5"] = "invalid-new" })
	again, err := e.svcs.Nodes.JoinPhone(ctx, paul.ID, first, "")
	require.NoError(t, err)
	e.hs.set(func(f *fakeHeadscale) { assert.Equal(t, "paul-b-phone", f.renamed["peer-100.64.0.5"], "named again") })
	assert.Equal(t, node.ID, again.ID)
	other, err := e.svcs.Nodes.JoinPhone(ctx, paul.ID, second, "")
	require.NoError(t, err)
	assert.Equal(t, "paul-b-phone-2", other.Name)

	// Someone else's machine is not taken over by signing in on it.
	_, err = e.svcs.Nodes.AllowPhone(ctx, e.org.ID, ravi.ID)
	require.NoError(t, err)
	_, err = e.svcs.Nodes.JoinPhone(ctx, ravi.ID, first, "")
	require.ErrorIs(t, err, service.ErrPhoneTaken)
	stored, _ = e.exists(t, node.ID)
	assert.Equal(t, paul.ID, *stored.OwnerID)
	assert.Empty(t, e.hs.deletedIDs())
	e.hs.set(func(f *fakeHeadscale) {
		assert.Equal(t, []string{"peer-100.64.0.5"}, f.expired, "refused, so off the network")
	})

	// A phone off the network is an ordinary day, not something to look at.
	require.NoError(t, e.db.Model(&meshdb.Node{}).Where("os = ?", meshdb.NodeOSPhone).Update("status", meshdb.NodeOffline).Error)
	overview, err := e.svcs.Overview.Get(ctx, e.org.ID, nil, true)
	require.NoError(t, err)
	for _, item := range overview.Attention {
		assert.NotEqual(t, "node_offline", item.Kind, item.Title)
	}

	_, err = e.svcs.Nodes.GetNodeMetrics(ctx, node.ID)
	assert.ErrorIs(t, err, service.ErrNodeMetricsUnsupported)
}

// An allowance that ran out, or whose person left, lets nothing join.
func TestAStalePhoneAllowanceIsRefused(t *testing.T) {
	ctx := context.Background()
	e := setupRemoval(t)
	u := phonePerson(t, e)
	require.NoError(t, e.db.Where("user_id = ?", u.ID).Delete(&meshdb.OrganizationMember{}).Error)
	_, err := e.svcs.Nodes.JoinPhone(ctx, u.ID, phoneTestKey, "")
	require.ErrorIs(t, err, service.ErrPhoneNotAllowed, "no longer a member")

	_, err = e.svcs.Orgs.AddMember(ctx, e.org.ID, service.AddMemberInput{Email: u.Email, Role: meshdb.RoleMember})
	require.NoError(t, err)
	require.NoError(t, e.db.Model(&meshdb.NodeProvisioningToken{}).Where("phone").Update("expires_at", time.Now().Add(-time.Minute)).Error)
	_, err = e.svcs.Nodes.JoinPhone(ctx, u.ID, phoneTestKey, "")
	require.ErrorIs(t, err, service.ErrPhoneNotAllowed, "expired")
	e.hs.set(func(f *fakeHeadscale) { assert.Empty(t, f.peers) })
}

// phonePerson is a member of e's organisation who may add a phone, with the
// key their phone waits with.
func phonePerson(t *testing.T, e removalEnv) meshdb.User {
	t.Helper()
	e.hs.set(func(f *fakeHeadscale) { f.waiting = map[string]string{phoneTestKey: "100.64.0.5"} })
	u := meshdb.User{Username: "paul", Email: "paul@example.com", Kind: meshdb.UserHuman}
	require.NoError(t, e.db.Create(&u).Error)
	_, err := e.svcs.Orgs.AddMember(context.Background(), e.org.ID, service.AddMemberInput{Email: u.Email, Role: meshdb.RoleMember})
	require.NoError(t, err)
	_, err = e.svcs.Nodes.AllowPhone(context.Background(), e.org.ID, u.ID)
	require.NoError(t, err)
	return u
}

const phoneTestKey = "Y31sIwpBotwFnTgVwXRzcgE7"

// The browser going away once Headscale has let the phone in does not leave it
// there with no node.
func TestAPhoneJoinOutlivesItsRequest(t *testing.T) {
	e := setupRemoval(t)
	paul := phonePerson(t, e)
	ctx, cancel := context.WithCancel(context.Background())
	e.hs.set(func(f *fakeHeadscale) { f.onRegister = cancel })
	node, err := e.svcs.Nodes.JoinPhone(ctx, paul.ID, phoneTestKey, "https://headscale.old.example")
	require.NoError(t, err)
	stored, _ := e.exists(t, node.ID)
	assert.Equal(t, "https://headscale.old.example", stored.ControlURL, "the address it joined through")
}

// Confirming twice at once adds the phone once, and the second does not undo
// the first.
func TestAPhoneConfirmedTwiceStaysOn(t *testing.T) {
	e := setupRemoval(t)
	paul := phonePerson(t, e)
	e.hs.set(func(f *fakeHeadscale) { f.onRegister = func() { delete(f.waiting, phoneTestKey) } })
	errs := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := e.svcs.Nodes.JoinPhone(context.Background(), paul.ID, phoneTestKey, "")
			errs <- err
		}()
	}
	if a, b := <-errs, <-errs; (a == nil) == (b == nil) {
		t.Fatalf("one join succeeds: %v, %v", a, b)
	}
	e.hs.set(func(f *fakeHeadscale) { assert.Len(t, f.peers, 1) })
}

// Signing in again on one's own computer brings it back, rather than signing
// it out as someone else's.
func TestSigningInAgainOnOnesOwnComputerKeepsIt(t *testing.T) {
	e := setupRemoval(t)
	paul := phonePerson(t, e)
	mac := meshdb.Node{OrganizationID: e.org.ID, Name: "paul-mac", TailscaleIP: "100.64.0.5", OS: meshdb.NodeOSDarwin, MeshRole: meshdb.MeshRoleMesh, OwnerID: &paul.ID}
	require.NoError(t, e.db.Create(&mac).Error)
	node, err := e.svcs.Nodes.JoinPhone(context.Background(), paul.ID, phoneTestKey, "")
	require.NoError(t, err)
	assert.Equal(t, mac.ID, node.ID)
	e.hs.set(func(f *fakeHeadscale) { assert.Empty(t, f.expired) })
}

// Mesh names are unique across the install: one another machine has is passed
// over, so the console and the mesh agree.
func TestAPhoneTakesANameFreeOnTheMesh(t *testing.T) {
	e := setupRemoval(t)
	paul := phonePerson(t, e)
	e.hs.set(func(f *fakeHeadscale) { f.renamed = map[string]string{"elsewhere": "paul-phone"} })
	node, err := e.svcs.Nodes.JoinPhone(context.Background(), paul.ID, phoneTestKey, "")
	require.NoError(t, err)
	assert.Equal(t, "paul-phone-2", node.Name)
	e.hs.set(func(f *fakeHeadscale) { assert.Equal(t, "paul-phone-2", f.renamed["peer-100.64.0.5"]) })
}

// Headscale being away is not the person's request having expired.
func TestAPhoneIsToldTheMeshIsAway(t *testing.T) {
	e := setupRemoval(t)
	paul := phonePerson(t, e)
	e.hs.set(func(f *fakeHeadscale) { f.down = true })
	_, err := e.svcs.Nodes.JoinPhone(context.Background(), paul.ID, phoneTestKey, "")
	require.ErrorIs(t, err, service.ErrPhoneMesh)
}

// Leaving an organisation takes its phone allowance along: it does not hide
// another organisation's, and does not come back with the person.
func TestAPhoneAllowanceGoesWithTheMembership(t *testing.T) {
	ctx := context.Background()
	e := setupRemoval(t)
	paul := phonePerson(t, e)
	other := meshdb.Organization{Name: "Other", Slug: "other-org"}
	require.NoError(t, e.db.Create(&other).Error)
	require.NoError(t, e.db.Create(&meshdb.OrganizationMember{OrganizationID: other.ID, UserID: paul.ID, Role: meshdb.RoleMember}).Error)
	_, err := e.svcs.Nodes.AllowPhone(ctx, other.ID, paul.ID)
	require.NoError(t, err)

	// However the membership ended, the other organisation's still counts.
	require.NoError(t, e.db.Where("organization_id = ? AND user_id = ?", e.org.ID, paul.ID).Delete(&meshdb.OrganizationMember{}).Error)
	row, err := e.svcs.Nodes.PhoneAllowance(ctx, paul.ID)
	require.NoError(t, err)
	assert.Equal(t, other.ID, row.OrganizationID)

	require.NoError(t, e.svcs.Orgs.RemoveMember(ctx, other.ID, paul.ID, service.MemberLeaving{}))
	_, err = e.svcs.Orgs.AddMember(ctx, other.ID, service.AddMemberInput{Email: paul.Email, Role: meshdb.RoleMember})
	require.NoError(t, err)
	_, err = e.svcs.Nodes.PhoneAllowance(ctx, paul.ID)
	require.ErrorIs(t, err, service.ErrPhoneNotAllowed)
}

// Someone removed from the organisation takes their phone off the network with
// them; their other machines stay, for an admin to give to someone else.
func TestAPhoneLeavesWithItsOwner(t *testing.T) {
	ctx := context.Background()
	e := setupRemoval(t)
	paul := phonePerson(t, e)
	phone, err := e.svcs.Nodes.JoinPhone(ctx, paul.ID, phoneTestKey, "")
	require.NoError(t, err)
	mac := meshdb.Node{OrganizationID: e.org.ID, Name: "paul-mac", TailscaleIP: "100.64.0.9", OS: meshdb.NodeOSDarwin, MeshRole: meshdb.MeshRoleMesh, OwnerID: &paul.ID}
	require.NoError(t, e.db.Create(&mac).Error)

	require.NoError(t, e.svcs.Orgs.RemoveMember(ctx, e.org.ID, paul.ID, service.MemberLeaving{}))
	stored, _ := e.exists(t, phone.ID)
	assert.NotNil(t, stored.RemovalRequestedAt, "on its way out in the same step, so nothing is lost if the API stops")

	e.svcs.Nodes.FinishPendingRemovals(ctx)
	_, there := e.exists(t, phone.ID)
	assert.False(t, there)
	assert.Equal(t, []string{"peer-100.64.0.5"}, e.hs.deletedIDs())
	stored, there = e.exists(t, mac.ID)
	require.True(t, there)
	assert.Nil(t, stored.RemovalRequestedAt)
}

// A machine is brought back only under its own organisation's allowance, and
// not while it is on its way out.
func TestAPhoneAllowanceBringsBackOnlyItsOwnOrganisationsMachines(t *testing.T) {
	ctx := context.Background()
	e := setupRemoval(t)
	paul := phonePerson(t, e)
	other := meshdb.Organization{Name: "Other", Slug: "other-org"}
	require.NoError(t, e.db.Create(&other).Error)
	mac := meshdb.Node{OrganizationID: other.ID, Name: "paul-mac", TailscaleIP: "100.64.0.5", OS: meshdb.NodeOSDarwin, MeshRole: meshdb.MeshRoleMesh, OwnerID: &paul.ID}
	require.NoError(t, e.db.Create(&mac).Error)
	_, err := e.svcs.Nodes.JoinPhone(ctx, paul.ID, phoneTestKey, "")
	require.ErrorIs(t, err, service.ErrPhoneTaken, "another organisation's machine")

	now := time.Now()
	require.NoError(t, e.db.Model(&mac).Updates(map[string]any{"organization_id": e.org.ID, "removal_requested_at": now}).Error)
	_, err = e.svcs.Nodes.JoinPhone(ctx, paul.ID, phoneTestKey, "")
	require.ErrorIs(t, err, service.ErrPhoneTaken, "a machine being removed")
	e.hs.set(func(f *fakeHeadscale) { assert.Len(t, f.expired, 2, "both signed out again") })
}

// Headscale 0.29 prefixes its keys; the format is left to Headscale, within
// bounds that keep its other /register pages its own.
func TestAPhoneKeyFromANewerHeadscale(t *testing.T) {
	ctx := context.Background()
	e := setupRemoval(t)
	paul := phonePerson(t, e)
	const newer = "hskey-authreq-Y31sIwpBotwFnTgVwXRzcgE7"
	e.hs.set(func(f *fakeHeadscale) { f.waiting = map[string]string{newer: "100.64.0.5"} })
	_, err := e.svcs.Nodes.JoinPhone(ctx, paul.ID, "confirm", "")
	require.ErrorIs(t, err, service.ErrPhoneKey, "too short to be a key")
	node, err := e.svcs.Nodes.JoinPhone(ctx, paul.ID, newer, "")
	require.NoError(t, err)
	assert.Equal(t, "100.64.0.5", node.TailscaleIP)
}
