package service

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/meshploy/packages/db"
	"gorm.io/gorm"
)

// A phone runs no join script. Its Tailscale app, pointed at Headscale, opens
// /register/<key> in the browser, which the edge sends to the console. An
// admin has allowed the person a phone beforehand, so signing in there is all
// that is left to do: no key is copied and nobody waits.

var (
	ErrPhoneNotAllowed = errors.New("no phone is waiting to be added for you: ask an admin to allow one, then try again")
	ErrPhoneKey        = errors.New("this request has expired: start again from the Tailscale app")
	ErrPhoneMesh       = errors.New("the mesh server does not answer: try again in a moment, and tell an admin if it lasts")
	ErrPhoneTaken      = errors.New("this device is already on the network as another machine: ask an admin to remove it first")
)

// phoneAllowanceTTL is how long a person has to add the phone.
const phoneAllowanceTTL = 24 * time.Hour

// phoneKey is any key Headscale might hand out (24 characters up to 0.28,
// "hskey-authreq-" and 24 from 0.29): Headscale decides whether it holds it.
// The same bounds as the Caddy redirect, whose minimum keeps Headscale's other
// /register pages ("confirm") its own.
var phoneKey = regexp.MustCompile(`^[A-Za-z0-9_-]{16,64}$`)

// AllowPhone lets a person of the organisation add one phone, until the time
// returned. It is a provisioning token nobody is shown: signing in as that
// person is what uses it.
func (s *NodeService) AllowPhone(ctx context.Context, orgID, userID uuid.UUID) (time.Time, error) {
	until := time.Now().Add(phoneAllowanceTTL)
	if err := s.checkOwner(ctx, orgID, userID); err != nil {
		return until, err
	}
	// Allowing someone again extends the leave they have: one person, one phone.
	again := s.db.WithContext(ctx).Model(&db.NodeProvisioningToken{}).
		Where("phone AND organization_id = ? AND created_by = ? AND used_at IS NULL", orgID, userID).
		Update("expires_at", until)
	if again.Error != nil || again.RowsAffected > 0 {
		return until, again.Error
	}
	return until, s.db.WithContext(ctx).Create(&db.NodeProvisioningToken{
		OrganizationID: orgID,
		TokenHash:      hashToken(rand.Text()),
		Label:          "Phone",
		ExpiresAt:      &until,
		CreatedBy:      &userID,
		MeshRole:       db.MeshRoleMesh,
		Phone:          true,
	}).Error
}

// PhoneAllowance is the leave this person has to add a phone, or
// ErrPhoneNotAllowed. One from an organisation they have left does not count.
func (s *NodeService) PhoneAllowance(ctx context.Context, userID uuid.UUID) (*db.NodeProvisioningToken, error) {
	var row db.NodeProvisioningToken
	err := s.db.WithContext(ctx).
		Where("phone AND created_by = ? AND used_at IS NULL AND expires_at > ?", userID, time.Now()).
		Where("organization_id IN (?)", s.db.Model(&db.OrganizationMember{}).Select("organization_id").Where("user_id = ?", userID)).
		Order("created_at").First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrPhoneNotAllowed
	}
	return &row, err
}

// JoinPhone puts the device holding a Headscale registration key on the mesh,
// as the machine of the person signed in on it. controlURL is the Headscale
// address it joined through; empty for the primary's.
func (s *NodeService) JoinPhone(ctx context.Context, userID uuid.UUID, key, controlURL string) (*db.Node, error) {
	if !phoneKey.MatchString(key) {
		return nil, ErrPhoneKey
	}
	row, err := s.PhoneAllowance(ctx, userID)
	if err != nil {
		return nil, err
	}
	if s.headscale == nil {
		return nil, ErrPhoneMesh
	}
	// Once Headscale lets the device in, the rest is done whether or not the
	// browser still waits: it would be on the mesh with no node here.
	ctx = context.WithoutCancel(ctx)
	// shortcut: a device Headscale lets in after the client's 5s timeout stays
	// on the mesh with no node until it signs in again; look its peer up then
	// if that is ever seen.
	peer, err := s.headscale.RegisterNode(ctx, cmp.Or(s.headscaleUser, "meshploy"), key)
	if err != nil {
		log.Printf("warning: phone registration refused by headscale: %v", err)
		if errors.Is(err, errRegistrationKey) {
			return nil, ErrPhoneKey
		}
		return nil, ErrPhoneMesh
	}

	node := &db.Node{}
	err = s.db.WithContext(ctx).Where("tailscale_ip = ?", peer.IPAddresses[0]).First(node).Error
	switch {
	case err == nil && node.OwnerID != nil && *node.OwnerID == userID &&
		node.OrganizationID == row.OrganizationID && node.RemovalRequestedAt == nil:
		// A device that signs in again keeps its peer, and so its node here,
		// but comes back under a name of its own.
		if err := s.headscale.RenameNode(ctx, peer.ID, node.Label()); err != nil {
			log.Printf("warning: name node %s on the mesh: %v", node.ID, err)
		}
	case errors.Is(err, gorm.ErrRecordNotFound):
		var name string
		if name, err = s.namePhone(ctx, row.OrganizationID, userID, peer.ID); err == nil {
			node, _, err = s.registerWithRow(ctx, *row, name, peer.IPAddresses[0], db.MeshRoleMesh, db.NodeOSPhone, nil)
		}
		if err != nil {
			// Off the mesh again: a peer with no node here belongs to nobody.
			if derr := s.headscale.DeleteNode(ctx, peer.ID); derr != nil {
				log.Printf("warning: phone peer %s left on the mesh: %v", peer.ID, derr)
			}
			return nil, err
		}
	default:
		// Registering let the device in, which is now refused. Its peer may be
		// another machine's, so it is signed out rather than deleted.
		if xerr := s.headscale.ExpireNode(ctx, peer.ID); xerr != nil {
			log.Printf("warning: refused phone peer %s left on the mesh: %v", peer.ID, xerr)
		}
		return nil, cmp.Or(err, ErrPhoneTaken)
	}
	if err := s.db.WithContext(ctx).Model(node).
		Updates(db.Node{HeadscaleID: peer.ID, ControlURL: controlURL}).Error; err != nil {
		log.Printf("warning: store the mesh peer of phone %s: %v", node.ID, err)
	}
	return node, nil
}

// namePhone names the peer "<username>-phone" on the mesh, numbered from the
// second on: Headscale refuses a phone's own name ("OnePlus 15") and invents
// one. Its names are unique across the install, other organisations included.
func (s *NodeService) namePhone(ctx context.Context, orgID, userID uuid.UUID, peerID string) (string, error) {
	var user db.User
	if err := s.db.WithContext(ctx).Select("username").First(&user, "id = ?", userID).Error; err != nil {
		return "", err
	}
	who := joinTokenName(user.Username)
	base := strings.TrimRight(who[:min(len(who), 50)], "-") + "-phone"
	for i := 1; ; i++ {
		name := base
		if i > 1 {
			name = fmt.Sprintf("%s-%d", base, i)
		}
		err := s.checkDisplayName(ctx, &db.Node{OrganizationID: orgID}, name)
		if errors.Is(err, ErrNodeNameTaken) {
			continue
		}
		if err != nil {
			return "", err
		}
		err = s.headscale.RenameNode(ctx, peerID, name)
		if err != nil && strings.Contains(err.Error(), "not unique") {
			continue
		}
		if err != nil {
			log.Printf("warning: name phone peer %s on the mesh: %v", peerID, err)
		}
		return name, nil
	}
}
