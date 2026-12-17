package service_test

import (
	"bufio"
	"context"
	"io"
	"mime/quotedprintable"
	"net"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	meshdb "github.com/meshploy/packages/db"
	"github.com/meshploy/packages/server/config"
	"github.com/meshploy/packages/server/service"
	"github.com/stretchr/testify/require"
)

// mailbox is an SMTP server that keeps what it is sent, and refuses every
// recipient while refuse is set.
type mailbox struct {
	sync.Mutex
	port   int
	refuse bool
	sent   []string
}

func (m *mailbox) last(t *testing.T) string {
	t.Helper()
	m.Lock()
	defer m.Unlock()
	require.NotEmpty(t, m.sent)
	body, err := io.ReadAll(quotedprintable.NewReader(strings.NewReader(m.sent[len(m.sent)-1])))
	require.NoError(t, err)
	return string(body)
}

func (m *mailbox) count() int { m.Lock(); defer m.Unlock(); return len(m.sent) }

func newMailbox(t *testing.T) *mailbox {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { l.Close() })
	m := &mailbox{port: l.Addr().(*net.TCPAddr).Port}
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go m.serve(conn)
		}
	}()
	return m
}

func (m *mailbox) serve(conn net.Conn) {
	defer conn.Close()
	r := bufio.NewReader(conn)
	say := func(s string) { _, _ = io.WriteString(conn, s+"\r\n") }
	say("220 test")
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		switch cmd := strings.ToUpper(strings.TrimSpace(line)); {
		case strings.HasPrefix(cmd, "RCPT"):
			m.Lock()
			refuse := m.refuse
			m.Unlock()
			if refuse {
				say("550 no such mailbox")
				continue
			}
			say("250 ok")
		case cmd == "DATA":
			say("354 go on")
			var msg strings.Builder
			for {
				line, err := r.ReadString('\n')
				if err != nil {
					return
				}
				if line == ".\r\n" {
					break
				}
				msg.WriteString(line)
			}
			m.Lock()
			m.sent = append(m.sent, msg.String())
			m.Unlock()
			say("250 ok")
		case cmd == "QUIT":
			say("221 bye")
			return
		default:
			say("250 ok")
		}
	}
}

// An invitation's link makes whoever opens it the person it names, so with
// email set up it goes to them and to nobody else.
func TestInvitationsAreEmailed(t *testing.T) {
	ctx := context.Background()
	gdb := newTestDB(t)
	svcs := service.New(gdb, &config.Config{JWTSecret: "test-secret", FrontendURL: "https://console.example.com/"})
	owner, err := svcs.Auth.Register(ctx, service.RegisterInput{Username: "alice", Email: "alice@example.com", Password: "password123"})
	require.NoError(t, err)
	orgs, err := svcs.Orgs.ListForUser(ctx, owner.ID)
	require.NoError(t, err)
	org := orgs[0]
	pending := func() []meshdb.OrgInvitation {
		list, err := svcs.Orgs.ListInvitations(ctx, org.ID)
		require.NoError(t, err)
		return list
	}

	// With no email settings it is a link to pass on, and cannot be sent.
	link, err := svcs.Orgs.CreateInvitation(ctx, org.ID, owner.ID, "link@example.com", meshdb.RoleMember)
	require.NoError(t, err)
	require.Nil(t, link.EmailedAt)
	require.ErrorIs(t, svcs.Orgs.SendInvitation(ctx, org.ID, link.ID), service.ErrNoEmailConfig)

	box := newMailbox(t)
	_, err = svcs.EmailConfig.Save(ctx, org.ID, service.SaveEmailConfigInput{Host: "127.0.0.1", Port: box.port, FromAddress: "hello@example.com"})
	require.NoError(t, err)

	inv, err := svcs.Orgs.CreateInvitation(ctx, org.ID, owner.ID, "bob@example.com", meshdb.RoleAdmin)
	require.NoError(t, err)
	require.NotNil(t, inv.EmailedAt)
	msg := box.last(t)
	require.Contains(t, msg, "To: bob@example.com\r\n")
	require.Contains(t, msg, "alice invited you to join "+org.Name+" as an admin.")
	require.Contains(t, msg, "https://console.example.com/register?token="+inv.Token)

	t.Run("again, but not at once", func(t *testing.T) {
		require.ErrorIs(t, svcs.Orgs.SendInvitation(ctx, org.ID, inv.ID), service.ErrInvitationJustSent)
		require.Equal(t, 1, box.count())
		long := time.Now().Add(-2 * time.Hour)
		require.NoError(t, gdb.Model(inv).Updates(map[string]any{"emailed_at": long, "expires_at": time.Now().Add(time.Hour)}).Error)
		require.NoError(t, svcs.Orgs.SendInvitation(ctx, org.ID, inv.ID))
		// The first email's link keeps working.
		require.Contains(t, box.last(t), "token="+inv.Token)
		got, err := svcs.Orgs.GetInvitationByToken(ctx, inv.Token)
		require.NoError(t, err)
		require.Greater(t, time.Until(got.ExpiresAt), 6*24*time.Hour)
	})

	t.Run("one made as a link gets a new link", func(t *testing.T) {
		require.NoError(t, svcs.Orgs.SendInvitation(ctx, org.ID, link.ID))
		_, err := svcs.Orgs.GetInvitationByToken(ctx, link.Token)
		require.Error(t, err)
		sent := regexp.MustCompile(`token=([0-9a-f]{64})`).FindStringSubmatch(box.last(t))[1]
		_, err = svcs.Orgs.AcceptInvitation(ctx, sent, "linked", "password123")
		require.NoError(t, err)
		require.ErrorIs(t, svcs.Orgs.SendInvitation(ctx, org.ID, link.ID), service.ErrInvitationNotFound)
	})

	t.Run("not from another organisation", func(t *testing.T) {
		other := meshdb.Organization{Name: "Other", Slug: "other"}
		require.NoError(t, gdb.Create(&other).Error)
		_, err := svcs.EmailConfig.Save(ctx, other.ID, service.SaveEmailConfigInput{Host: "127.0.0.1", Port: box.port, FromAddress: "x@example.com"})
		require.NoError(t, err)
		require.ErrorIs(t, svcs.Orgs.SendInvitation(ctx, other.ID, inv.ID), service.ErrInvitationNotFound)
	})

	t.Run("a failed email keeps nothing new", func(t *testing.T) {
		box.Lock()
		box.refuse = true
		box.Unlock()
		before := len(pending())
		_, err := svcs.Orgs.CreateInvitation(ctx, org.ID, owner.ID, "carol@example.com", meshdb.RoleMember)
		require.ErrorIs(t, err, service.ErrInvitationNotSent)
		require.ErrorContains(t, err, "no such mailbox")
		require.Len(t, pending(), before)

		long := time.Now().Add(-2 * time.Hour).Truncate(time.Second)
		require.NoError(t, gdb.Model(inv).Update("emailed_at", long).Error)
		require.ErrorIs(t, svcs.Orgs.SendInvitation(ctx, org.ID, inv.ID), service.ErrInvitationNotSent)
		// So it can be tried again without waiting.
		var after meshdb.OrgInvitation
		require.NoError(t, gdb.First(&after, "id = ?", inv.ID).Error)
		require.Equal(t, long.Unix(), after.EmailedAt.Unix())
		require.Equal(t, inv.Token, after.Token)
	})

	t.Run("only to a bare address", func(t *testing.T) {
		for _, email := range []string{"Bob <bob@example.com>", "bob@example.com\r\nBcc: eve@example.com", "bob"} {
			_, err := svcs.Orgs.CreateInvitation(ctx, org.ID, owner.ID, email, meshdb.RoleMember)
			require.ErrorIs(t, err, service.ErrInvitationAddress, email)
		}
	})
}
