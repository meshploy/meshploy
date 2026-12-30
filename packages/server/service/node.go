package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/meshploy/packages/hostagent"
	"log"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/meshploy/packages/db"
	appk8s "github.com/meshploy/packages/server/k8s"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"k8s.io/client-go/kubernetes"
)

// ErrNodeMetricsUnsupported is returned for a node whose exporter Meshploy
// cannot read yet. A Windows machine runs windows_exporter, whose metric names
// are not node_exporter's; saying so beats showing an empty machine.
var ErrNodeMetricsUnsupported = errors.New("metrics are not collected from this kind of machine")

// GetNodeMetrics scrapes live resource metrics from node_exporter on the node.
// Returns a non-nil error when node_exporter is unreachable (not installed).
func (s *NodeService) GetNodeMetrics(ctx context.Context, nodeID uuid.UUID) (*NodeMetrics, error) {
	node, err := s.Get(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	if node.TailscaleIP == "" {
		return nil, fmt.Errorf("node has no mesh IP")
	}
	if node.OS == db.NodeOSWindows || node.OS == db.NodeOSPhone {
		return nil, ErrNodeMetricsUnsupported
	}
	// When the API runs in Docker it cannot reach the gateway's own Tailscale IP
	// (a host-local interface) directly. Use the Docker bridge gateway IP instead,
	// which node_exporter also listens on for gateway nodes.
	scrapeIP := node.TailscaleIP
	if s.hostGatewayIP != "" && s.gatewayIP != "" && node.TailscaleIP == s.gatewayIP {
		scrapeIP = s.hostGatewayIP
	}
	return scrapeNodeExporter(ctx, scrapeIP)
}

type NodeService struct {
	db            *gorm.DB
	gatewayIP     string // gateway mesh IP (MESH_IP) — used to detect self-scrape
	hostGatewayIP string // Docker bridge host IP (HOST_GATEWAY_IP) — used instead of gatewayIP when API is in Docker
	apiPort       int    // API_PORT: where this API answers on the mesh address
	headscale     *HeadscaleService
	limits        Limits         // MACHINE_LIMIT: how many machines that run apps an org may have
	domains       *DomainService // where the public Headscale URL a joining machine needs comes from
	headscaleUser string         // HEADSCALE_USER — whose pre-auth keys those are
	notif         *NotificationService
	k8s           kubernetes.Interface // nil without a cluster; removal then skips that step
	cluster       appk8s.Driver        // prunes a node's images; nil exactly when k8s is
	// builderImage is the builder kept on build nodes (BUILDER_IMAGE); empty
	// is the driver's own.
	builderImage string

	// agent is the cluster when it is reached through a cluster agent, which
	// registration points at the agent; nil otherwise, and then no agent
	// registers. onClusterAgent runs each time it is pointed at one.
	agent          *appk8s.AgentCluster
	onClusterAgent []func(ctx context.Context)
	// k3sToken is the server's token from the config (K3S_TOKEN), for a
	// gateway whose token file the API cannot read.
	k3sToken string
	// host is the host agent's folder, which on an agent API is the edge's.
	host hostagent.Folder
	// nodePorts is told whether the edge binds published ports to the mesh.
	nodePorts func(meshOnly bool)
}

// StartNodeMonitor polls Headscale every 2 minutes, keeps each node's stored
// status to whether its mesh peer is connected, and dispatches node.offline
// and node.online notifications when that changes. The stored status is what
// the overview, placement and a route's gateway read, so a node that is gone
// reads offline even when the cluster it was in can no longer be asked.
func (s *NodeService) StartNodeMonitor(ctx context.Context) {
	offlineNotified := make(map[uuid.UUID]bool)
	s.checkNodeOnlineStatus(ctx, offlineNotified)
	ticker := time.NewTicker(2 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.checkNodeOnlineStatus(ctx, offlineNotified)
		}
	}
}

func (s *NodeService) checkNodeOnlineStatus(ctx context.Context, offlineNotified map[uuid.UUID]bool) {
	// Select on the mesh IP rather than headscale_id: a node that registered
	// while the Headscale credential was dead never got an ID stored, and
	// filtering on it would exclude that node from monitoring forever.
	var nodes []db.Node
	if err := s.db.WithContext(ctx).Where("tailscale_ip <> ''").Find(&nodes).Error; err != nil {
		return
	}
	hsNodes, err := s.headscale.ListNodes(ctx)
	if err != nil {
		return
	}
	peerByID := make(map[string]HeadscaleNode, len(hsNodes))
	peerByIP := make(map[string]HeadscaleNode, len(hsNodes))
	for _, hn := range hsNodes {
		peerByID[hn.ID] = hn
		if len(hn.IPAddresses) > 0 {
			peerByIP[hn.IPAddresses[0]] = hn
		}
	}
	for _, node := range nodes {
		peer, known := peerByID[node.HeadscaleID]
		if !known {
			// Fall back to the mesh IP and repair the missing link, so one
			// outage does not orphan a node past the end of that outage.
			if p, found := peerByIP[node.TailscaleIP]; found {
				peer, known = p, true
				if err := s.SetHeadscaleID(ctx, node.ID, p.ID); err != nil {
					log.Printf("warning: monitor backfill headscale_id for node %s: %v", node.ID, err)
				}
			}
		}
		if known {
			s.keepGivenName(ctx, &node, peer)
		}
		if !known && node.HeadscaleID == "" {
			// Never linked to a mesh peer at all - a row registered out of band
			// that never joined. There is no online -> offline transition here,
			// so stay quiet rather than inventing one.
			continue
		}
		isOnline := known && peer.Online
		want := db.NodeOffline
		if isOnline {
			want = db.NodeOnline
		}
		if node.Status != want {
			if err := s.db.WithContext(ctx).Model(&db.Node{}).Where("id = ?", node.ID).Update("status", want).Error; err != nil {
				log.Printf("warning: monitor store status of node %s: %v", node.ID, err)
			}
		}
		// A phone comes and goes all day: nobody wants to hear of it.
		if s.notif == nil || node.OS == db.NodeOSPhone {
			continue
		}
		wasOffline := offlineNotified[node.ID]
		if !isOnline && !wasOffline {
			offlineNotified[node.ID] = true
			s.notif.Dispatch(ctx, node.OrganizationID, "node.offline", NotificationData{
				NodeName: node.Label(),
				Link:     "/nodes/" + node.ID.String(),
			})
		} else if isOnline && wasOffline {
			delete(offlineNotified, node.ID)
			// Only after an offline was reported: a node that was never
			// announced as down has nothing to come back from.
			s.notif.Dispatch(ctx, node.OrganizationID, "node.online", NotificationData{
				NodeName: node.Label(),
				Link:     "/nodes/" + node.ID.String(),
			})
		}
	}
}

func (s *NodeService) List(ctx context.Context, orgID uuid.UUID) ([]db.Node, error) {
	nodes := make([]db.Node, 0)
	err := s.db.WithContext(ctx).Where("organization_id = ?", orgID).Find(&nodes).Error
	return nodes, err
}

func (s *NodeService) Get(ctx context.Context, nodeID uuid.UUID) (*db.Node, error) {
	var node db.Node
	err := s.db.WithContext(ctx).First(&node, "id = ?", nodeID).Error
	return &node, err
}

// GetInOrg is orgID's node nodeID. Another organization's node is not found,
// as an unknown one is: what a path names under an organization is that
// organization's, whoever asks.
func (s *NodeService) GetInOrg(ctx context.Context, orgID, nodeID uuid.UUID) (*db.Node, error) {
	var node db.Node
	err := s.db.WithContext(ctx).First(&node, "id = ? AND organization_id = ?", nodeID, orgID).Error
	return &node, err
}

// CheckMachineLimit says whether the org has room for one more machine that
// runs apps, before one is added by hand.
func (s *NodeService) CheckMachineLimit(ctx context.Context, orgID uuid.UUID) error {
	return checkMachineLimit(ctx, s.db, s.limits, orgID, db.MeshRoleWorkloadBuilder)
}

// Register creates a new node. Pass db.K3sRoleServer as the optional role to
// mark the gateway node; defaults to db.K3sRoleAgent if omitted.
func (s *NodeService) Register(ctx context.Context, orgID uuid.UUID, name, tailscaleIP string, role ...db.K3sRole) (*db.Node, error) {
	k3sRole := db.K3sRoleAgent
	if len(role) > 0 && role[0] != "" {
		k3sRole = role[0]
	}
	// Meter worker nodes only - the gateway is fixed overhead, not capacity,
	// and counting it would make an HA gateway consume the customer's allowance.
	if k3sRole != db.K3sRoleServer {
		if err := checkQuota(ctx, orgID, QuotaNode); err != nil {
			return nil, err
		}
	}
	// Server nodes are the running gateway - seed them as online.
	// Agent nodes start offline until their first heartbeat.
	status := db.NodeOffline
	if k3sRole == db.K3sRoleServer {
		status = db.NodeOnline
	}
	node := db.Node{
		OrganizationID: orgID,
		Name:           name,
		TailscaleIP:    tailscaleIP,
		Status:         status,
		K3sRole:        k3sRole,
	}
	// A machine joining from elsewhere was handed the primary's headscale name,
	// and keeps using it until it is moved. The gateway reaches Headscale over
	// loopback and depends on no name at all.
	if k3sRole != db.K3sRoleServer && s.domains != nil {
		node.ControlURL = s.domains.PlatformURL(ctx, orgID, "headscale")
	}
	err := s.db.WithContext(ctx).Create(&node).Error
	return &node, err
}

type UpdateNodeInput struct {
	DisplayName string      // empty = no change; the hostname in Name is never changed
	K3sRole     db.K3sRole  // empty = no change
	MeshRole    db.MeshRole // empty = no change
}

// ErrMeshRoleSwitch refuses moving a node into or out of the mesh-only role:
// that means installing or removing K3s on the machine, which the API cannot do.
var ErrMeshRoleSwitch = errors.New("a node moves into or out of the cluster on the machine itself: " +
	"a mesh-only node joins by installing K3s there, and a cluster node becomes mesh only by removing it")

var (
	ErrNodeNameInvalid = errors.New("a node name is lowercase letters, digits and hyphens, at most 63, starting and ending with a letter or digit")
	ErrNodeNameTaken   = errors.New("another node in this organisation already has that name")
	ErrMeshRename      = errors.New("the mesh refused the new name")
	ErrNodeNameOnMesh  = errors.New("another machine on the mesh already has that name")
	ErrMeshPeerClaimed = errors.New("another node claims this machine's mesh address, so its mesh name is not changed from here")
)

// nodeName is a DNS label, which is what MagicDNS makes of it.
var nodeName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// checkDisplayName refuses a name MagicDNS cannot carry, or one another node
// of the organisation is called by.
func (s *NodeService) checkDisplayName(ctx context.Context, node *db.Node, name string) error {
	if !nodeName.MatchString(name) {
		return ErrNodeNameInvalid
	}
	var n int64
	if err := s.db.WithContext(ctx).Model(&db.Node{}).
		Where("organization_id = ? AND id <> ? AND (display_name = ? OR (display_name = '' AND name = ?))", node.OrganizationID, node.ID, name, name).
		Count(&n).Error; err != nil {
		return err
	}
	if n > 0 {
		return ErrNodeNameTaken
	}
	return nil
}

// meshPeer is the node's Headscale peer, found as the node monitor finds it:
// by its stored ID, else by its mesh address, since a machine that joined
// again has a new ID. Nil when there is no Headscale or no such peer.
func (s *NodeService) meshPeer(ctx context.Context, node *db.Node) (*HeadscaleNode, error) {
	if s.headscale == nil {
		return nil, nil
	}
	peers, err := s.headscale.ListNodes(ctx)
	if err != nil {
		return nil, err
	}
	var peer *HeadscaleNode
	for i := range peers {
		if node.HeadscaleID != "" && peers[i].ID == node.HeadscaleID {
			peer = &peers[i]
			break
		}
		if node.TailscaleIP != "" && slices.Contains(peers[i].IPAddresses, node.TailscaleIP) {
			peer = &peers[i]
		}
	}
	if peer == nil {
		return nil, nil
	}
	if err := s.peerClaimed(ctx, node, peer); err != nil {
		return nil, err
	}
	return peer, nil
}

// peerClaimed refuses a peer another node, in any organisation, claims too:
// a node row says what mesh address it has, and an admin may write any.
func (s *NodeService) peerClaimed(ctx context.Context, node *db.Node, peer *HeadscaleNode) error {
	var claimed int64
	q := s.db.WithContext(ctx).Model(&db.Node{}).Where("id <> ?", node.ID)
	if len(peer.IPAddresses) > 0 {
		q = q.Where("headscale_id = ? OR tailscale_ip IN ?", peer.ID, peer.IPAddresses)
	} else {
		q = q.Where("headscale_id = ?", peer.ID)
	}
	if err := q.Count(&claimed).Error; err != nil {
		return err
	}
	if claimed > 0 {
		return ErrMeshPeerClaimed
	}
	return nil
}

// keepGivenName gives the node's peer the name given in the console whenever
// it carries another: a machine that joined or registered again comes back
// under its hostname, and a rename Headscale refused is tried again next pass.
func (s *NodeService) keepGivenName(ctx context.Context, node *db.Node, peer HeadscaleNode) {
	if node.DisplayName == "" || peer.GivenName == node.DisplayName {
		return
	}
	// The pass read the node at its start: name the peer as the node is now,
	// so a rename made in the console meanwhile is not undone.
	var now db.Node
	if err := s.db.WithContext(ctx).Select("display_name").First(&now, "id = ?", node.ID).Error; err != nil ||
		now.DisplayName == "" || now.DisplayName == peer.GivenName {
		return
	}
	// A peer found by mesh address may be another machine's.
	if !strings.EqualFold(peer.Name, node.Name) {
		log.Printf("warning: monitor leaves peer %s named %q: its machine %q is not node %s (%q)", peer.ID, peer.GivenName, peer.Name, node.ID, node.Name)
		return
	}
	if err := s.peerClaimed(ctx, node, &peer); err != nil {
		log.Printf("warning: monitor leaves peer %s named %q: %v", peer.ID, peer.GivenName, err)
		return
	}
	if err := s.headscale.RenameNode(ctx, peer.ID, now.DisplayName); err != nil {
		log.Printf("warning: monitor rename peer %s to %q: %v", peer.ID, now.DisplayName, err)
	}
}

func (s *NodeService) Update(ctx context.Context, nodeID uuid.UUID, in UpdateNodeInput) (*db.Node, error) {
	var node db.Node
	if err := s.db.WithContext(ctx).First(&node, "id = ?", nodeID).Error; err != nil {
		return nil, err
	}
	if in.MeshRole != "" && in.MeshRole != node.MeshRole &&
		(in.MeshRole == db.MeshRoleMesh || node.MeshRole == db.MeshRoleMesh) {
		return nil, ErrMeshRoleSwitch
	}
	updates := map[string]any{}
	meshUndo := func() {}
	if in.DisplayName != "" && in.DisplayName != node.Label() {
		if err := s.checkDisplayName(ctx, &node, in.DisplayName); err != nil {
			return nil, err
		}
		// Headscale first: a name it refuses changes nothing here either.
		peer, err := s.meshPeer(ctx, &node)
		if errors.Is(err, ErrMeshPeerClaimed) {
			return nil, err
		}
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrMeshRename, err)
		}
		if peer != nil && peer.GivenName != in.DisplayName { // already given: a retry after a failed save
			if err := s.headscale.RenameNode(ctx, peer.ID, in.DisplayName); err != nil {
				// Headscale's names are unique across the install, other organisations' machines included.
				if strings.Contains(err.Error(), "not unique") {
					return nil, ErrNodeNameOnMesh
				}
				return nil, fmt.Errorf("%w: %v", ErrMeshRename, err)
			}
			meshUndo = func() { _ = s.headscale.RenameNode(context.WithoutCancel(ctx), peer.ID, peer.GivenName) }
		}
		if peer != nil && peer.ID != node.HeadscaleID {
			updates["headscale_id"] = peer.ID
		}
		updates["display_name"] = in.DisplayName
	}
	if in.K3sRole != "" {
		updates["k3s_role"] = in.K3sRole
	}
	if in.MeshRole != "" {
		updates["mesh_role"] = in.MeshRole
	}
	if len(updates) > 0 {
		if err := s.db.WithContext(ctx).Model(&node).Updates(updates).Error; err != nil {
			meshUndo() // so the mesh does not keep a name Meshploy never took
			return nil, err
		}
		// Re-fetch so the returned struct reflects the persisted values.
		if err := s.db.WithContext(ctx).First(&node, "id = ?", nodeID).Error; err != nil {
			return nil, err
		}
	}
	return &node, nil
}

// SetHeadscaleID stores the Headscale peer ID on the node for stable lookups.
// Called after self-registration and as a lazy backfill during enrichNodes.
func (s *NodeService) SetPublicIP(ctx context.Context, nodeID uuid.UUID, publicIP string) error {
	return s.db.WithContext(ctx).Model(&db.Node{}).Where("id = ?", nodeID).Update("public_ip", publicIP).Error
}

func (s *NodeService) SetHeadscaleID(ctx context.Context, nodeID uuid.UUID, headscaleID string) error {
	return s.db.WithContext(ctx).Model(&db.Node{}).Where("id = ?", nodeID).Update("headscale_id", headscaleID).Error
}

// UpdateRole sets the k3s role on a node. Used internally during gateway seeding.
func (s *NodeService) UpdateRole(ctx context.Context, nodeID uuid.UUID, role db.K3sRole) error {
	return s.db.WithContext(ctx).Model(&db.Node{}).Where("id = ?", nodeID).Update("k3s_role", role).Error
}

func (s *NodeService) Delete(ctx context.Context, nodeID uuid.UUID) error {
	return s.db.WithContext(ctx).Delete(&db.Node{}, "id = ?", nodeID).Error
}

// GenerateRegistrationToken creates or replaces the org's node registration
// token and returns the new token string. Format: mreg-<32 random hex bytes>.
func (s *NodeService) GenerateRegistrationToken(ctx context.Context, orgID uuid.UUID) (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("generate token: %w", err)
	}
	token := "mreg-" + hex.EncodeToString(raw)

	row := db.NodeRegistrationToken{
		OrganizationID: orgID,
		Token:          token,
	}
	// Upsert: replace token if one already exists for this org.
	err := s.db.WithContext(ctx).
		Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "organization_id"}},
			DoUpdates: clause.AssignmentColumns([]string{"token", "updated_at"}),
		}).
		Create(&row).Error
	if err != nil {
		return "", err
	}
	return token, nil
}

// OrgIDFromToken resolves a registration token to its organisation ID.
// Returns an error if the token is invalid.
func (s *NodeService) OrgIDFromToken(ctx context.Context, token string) (uuid.UUID, error) {
	var row db.NodeRegistrationToken
	if err := s.db.WithContext(ctx).Where("token = ?", token).First(&row).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			return uuid.Nil, fmt.Errorf("invalid registration token")
		}
		return uuid.Nil, err
	}
	return row.OrganizationID, nil
}

// GetRegistrationToken returns the current registration token for the org,
// or an empty string if none has been generated yet.
func (s *NodeService) GetRegistrationToken(ctx context.Context, orgID uuid.UUID) (string, error) {
	var row db.NodeRegistrationToken
	err := s.db.WithContext(ctx).
		Where("organization_id = ?", orgID).
		First(&row).Error
	if err == gorm.ErrRecordNotFound {
		return "", nil
	}
	return row.Token, err
}

// RegisterWithToken validates a node registration token and creates the node.
// Returns the new node, or an error if the token is invalid.
// An optional MeshRole sets the scheduling role (defaults to MeshRoleWorkloadBuilder).
func (s *NodeService) RegisterWithToken(ctx context.Context, token, name, tailscaleIP string, meshRole db.MeshRole, nodeOS db.NodeOS) (*db.Node, error) {
	var row db.NodeRegistrationToken
	if err := s.db.WithContext(ctx).Where("token = ?", token).First(&row).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, fmt.Errorf("invalid registration token")
		}
		return nil, err
	}
	role, nodeOS, err := joinRole(meshRole, nodeOS)
	if err != nil {
		return nil, err
	}
	if err := checkMachineLimit(ctx, s.db, s.limits, row.OrganizationID, role); err != nil {
		return nil, err
	}
	node, err := s.Register(ctx, row.OrganizationID, name, tailscaleIP)
	if err != nil {
		return nil, err
	}
	if err := s.db.WithContext(ctx).Model(node).Updates(map[string]any{"mesh_role": role, "os": nodeOS, "needs_review": true}).Error; err != nil {
		return nil, err
	}
	node.MeshRole, node.OS, node.NeedsReview = role, nodeOS, true
	s.announceJoin(ctx, node)
	return node, nil
}

// announceJoin tells the organisation a machine joined by itself: whether it
// was expected is the reader's to judge, as with a member joining.
func (s *NodeService) announceJoin(ctx context.Context, node *db.Node) {
	if s.notif == nil {
		return
	}
	detail := fmt.Sprintf("%s joined as %s", node.Label(), joinedAs(node))
	if node.OwnerID != nil {
		var owner db.User
		if err := s.db.WithContext(ctx).Select("username").First(&owner, "id = ?", *node.OwnerID).Error; err == nil && owner.Username != "" {
			detail += ", owned by " + owner.Username
		}
	}
	s.notif.Dispatch(ctx, node.OrganizationID, "node.joined", NotificationData{
		NodeName: node.Label(), Detail: detail, Link: "/nodes/" + node.ID.String(),
	})
}

// joinedAs is what a machine joined as, in words: "a mesh-only Mac".
func joinedAs(n *db.Node) string {
	kind := map[db.NodeOS]string{db.NodeOSDarwin: "Mac", db.NodeOSWindows: "Windows machine", db.NodeOSPhone: "phone"}[n.OS]
	if kind == "" {
		kind = "Linux machine"
	}
	if n.MeshRole == db.MeshRoleMesh {
		return "a mesh-only " + kind
	}
	return "a cluster node (" + kind + ")"
}

// MarkReviewed records that an admin has looked at a machine that joined by
// itself.
func (s *NodeService) MarkReviewed(ctx context.Context, orgID, nodeID uuid.UUID) (*db.Node, error) {
	var node db.Node
	if err := s.db.WithContext(ctx).First(&node, "id = ? AND organization_id = ?", nodeID, orgID).Error; err != nil {
		return nil, err
	}
	if err := s.db.WithContext(ctx).Model(&node).Update("needs_review", false).Error; err != nil {
		return nil, err
	}
	return &node, nil
}

// ErrNonLinuxClusterRole refuses a cluster role for a machine that cannot run
// K3s. A Windows or macOS machine joins the mesh and nothing else.
var ErrNonLinuxClusterRole = errors.New("only a Linux machine can join the cluster: " +
	"a Windows or macOS machine joins as a mesh-only node")

// joinRole resolves the role and OS a joining machine is recorded with, and
// refuses a cluster role for one that is not Linux. It runs before a node is
// created or a token spent, so a refused machine costs nothing to retry.
//
// An empty OS is Linux: install.sh sends none, and runs nowhere else.
func joinRole(requested db.MeshRole, nodeOS db.NodeOS) (db.MeshRole, db.NodeOS, error) {
	if nodeOS == "" {
		nodeOS = db.NodeOSLinux
	}
	if nodeOS != db.NodeOSLinux {
		if requested != "" && requested != db.MeshRoleMesh {
			return "", "", ErrNonLinuxClusterRole
		}
		return db.MeshRoleMesh, nodeOS, nil
	}
	if requested == "" {
		requested = db.MeshRoleWorkloadBuilder
	}
	return requested, nodeOS, nil
}

// ErrOwnerNotMember is an owner given to a machine who is not a person in its
// organisation.
var ErrOwnerNotMember = errors.New("the owner must be a person in this organisation")

// checkOwner refuses an owner who is not a person in the organisation.
func (s *NodeService) checkOwner(ctx context.Context, orgID, userID uuid.UUID) error {
	var n int64
	if err := s.db.WithContext(ctx).Model(&db.OrganizationMember{}).
		Joins("JOIN users ON users.id = organization_members.user_id").
		Where("organization_members.organization_id = ? AND organization_members.user_id = ? AND users.kind = ?", orgID, userID, db.UserHuman).
		Count(&n).Error; err != nil {
		return err
	}
	if n == 0 {
		return ErrOwnerNotMember
	}
	return nil
}

// SetOwner gives a machine to a person in its organisation, or to the
// organisation itself (nil): the machine then reaches on the mesh what that
// person may use.
func (s *NodeService) SetOwner(ctx context.Context, orgID, nodeID uuid.UUID, ownerID *uuid.UUID) (*db.Node, error) {
	var node db.Node
	if err := s.db.WithContext(ctx).First(&node, "id = ? AND organization_id = ?", nodeID, orgID).Error; err != nil {
		return nil, err
	}
	if ownerID != nil {
		if err := s.checkOwner(ctx, orgID, *ownerID); err != nil {
			return nil, err
		}
	}
	if err := s.db.WithContext(ctx).Model(&node).Update("owner_id", ownerID).Error; err != nil {
		return nil, err
	}
	node.OwnerID = ownerID
	return &node, nil
}

// ─── Provisioning tokens ──────────────────────────────────────────────────────

// CreateProvisioningToken generates a single-use provisioning token for the org.
// Format: mprov-<32 random hex bytes>. The plaintext is returned once - only
// its SHA-256 hash is persisted.
func (s *NodeService) CreateProvisioningToken(ctx context.Context, orgID uuid.UUID, label string, expiresAt *time.Time, meshRole ...db.MeshRole) (string, *db.NodeProvisioningToken, error) {
	return s.CreateProvisioningTokenBy(ctx, orgID, nil, label, expiresAt, meshRole...)
}

// CreateProvisioningTokenBy is CreateProvisioningToken minted by a person, who
// owns the machine that joins with it.
func (s *NodeService) CreateProvisioningTokenBy(ctx context.Context, orgID uuid.UUID, createdBy *uuid.UUID, label string, expiresAt *time.Time, meshRole ...db.MeshRole) (string, *db.NodeProvisioningToken, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", nil, fmt.Errorf("generate provisioning token: %w", err)
	}
	plaintext := "mprov-" + hex.EncodeToString(raw)

	// A token with no expiry given gets one anyway: it joins a machine to the
	// mesh and is made to be pasted within the minute, so an abandoned one must
	// not stay valid for ever. A caller who needs longer says so.
	if expiresAt == nil {
		at := time.Now().Add(provisioningTokenTTL)
		expiresAt = &at
	}
	row := db.NodeProvisioningToken{
		OrganizationID: orgID,
		TokenHash:      hashToken(plaintext),
		Label:          label,
		ExpiresAt:      expiresAt,
		CreatedBy:      createdBy,
	}
	if len(meshRole) > 0 {
		row.MeshRole = meshRole[0]
	}
	if err := s.db.WithContext(ctx).Create(&row).Error; err != nil {
		return "", nil, err
	}
	return plaintext, &row, nil
}

// ErrProjectJoinMeshOnly is a machine asking to be in the cluster with a
// token minted to join someone's own computer to a project.
var ErrProjectJoinMeshOnly = errors.New("this token joins a computer to the network only: it cannot put a machine in the cluster")

// CreateProjectJoinToken mints a token for a person to join their own
// computer to a project, which may be one of its levels: the computer belongs
// to the project itself. It is the token a member may mint without being an
// admin, so everything about it is fixed here rather than asked: the machine
// joins the network only, never the cluster, and it is the caller's.
func (s *NodeService) CreateProjectJoinToken(ctx context.Context, projectID, createdBy uuid.UUID, label string, expiresAt *time.Time) (string, *db.NodeProvisioningToken, error) {
	orgID, rootID, err := quotaProject(ctx, s.db, projectID)
	if err != nil {
		return "", nil, err
	}
	if err := checkProjectQuota(ctx, s.db, rootID, QuotaComputer, 0); err != nil {
		return "", nil, err
	}
	plaintext, row, err := s.CreateProvisioningTokenBy(ctx, orgID, &createdBy, label, expiresAt, db.MeshRoleMesh)
	if err != nil {
		return "", nil, err
	}
	if err := s.db.WithContext(ctx).Model(row).Update("project_id", rootID).Error; err != nil {
		return "", nil, err
	}
	row.ProjectID = &rootID
	return plaintext, row, nil
}

// Provisioning is what a machine is told before it can join anything.
//
// It is deliberately the smaller half of joining. The call is public - a
// machine being provisioned has no session and no mesh address yet - so it
// hands back only what is needed to reach the mesh: where Headscale is, and a
// key to join it with. Everything else, the k3s join token included, is asked
// for afterwards from inside the mesh, where the caller has had to prove it got
// there. A leaked one-liner then costs an unknown peer on the mesh, which
// Headscale can be told to drop, and not the cluster's join token.
type Provisioning struct {
	HeadscaleURL string      `json:"headscale_url"`
	PreAuthKey   string      `json:"preauth_key"`
	APIMeshURL   string      `json:"api_mesh_url"`
	MeshRole     db.MeshRole `json:"mesh_role"`
	// ClusterAgent is a token for the server that holds the cluster and its
	// agent: the machine installs as an edge, not a worker.
	ClusterAgent bool `json:"cluster_agent,omitempty"`
}

// Provision validates a provisioning token and mints the mesh credentials for
// one machine.
//
// It does not consume the token: registration does that, from inside the mesh,
// once the machine has actually joined. What it does stamp is ProvisionedAt, so
// one token cannot mint mesh credentials over and over.
func (s *NodeService) Provision(ctx context.Context, token string) (*Provisioning, error) {
	// The credential is checked before anything about this gateway is: a
	// caller holding a token that is not good has no business learning how the
	// server is configured, and a token that is spent is spent whatever the
	// mesh looks like.
	var row db.NodeProvisioningToken
	if err := s.db.WithContext(ctx).Where("token_hash = ?", hashToken(token)).First(&row).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, fmt.Errorf("invalid provisioning token")
		}
		return nil, err
	}
	if row.UsedAt != nil {
		return nil, fmt.Errorf("provisioning token already used")
	}
	if row.ProvisionedAt != nil {
		return nil, fmt.Errorf("provisioning token already provisioned a machine")
	}
	if row.ExpiresAt != nil && time.Now().After(*row.ExpiresAt) {
		return nil, fmt.Errorf("provisioning token expired")
	}

	if s.headscale == nil {
		return nil, fmt.Errorf("this gateway has no mesh: Headscale is not configured")
	}
	// The machine asking is outside the gateway, so it needs the name the
	// internet reaches Headscale by - not the address the API uses for it.
	controlURL := ""
	if s.domains != nil {
		controlURL = s.domains.PlatformURL(ctx, row.OrganizationID, "headscale")
	}
	if controlURL == "" {
		return nil, fmt.Errorf("this gateway has no public domain for a machine to join through")
	}

	user := s.headscaleUser
	if user == "" {
		user = "meshploy"
	}
	key, err := s.headscale.CreatePreAuthKeyWith(ctx, user, false, preAuthKeyTTL)
	if err != nil {
		return nil, fmt.Errorf("mint a mesh key: %w", err)
	}

	now := time.Now()
	if err := s.db.WithContext(ctx).Model(&row).Update("provisioned_at", &now).Error; err != nil {
		return nil, err
	}

	role := row.MeshRole
	if role == "" {
		role = db.MeshRoleWorkloadBuilder
	}
	gateway := s.gatewayIP
	if gateway == "" {
		gateway = "100.64.0.1"
	}
	port := s.apiPort
	if port == 0 {
		port = 4000
	}
	return &Provisioning{
		HeadscaleURL: controlURL,
		PreAuthKey:   key.Key,
		APIMeshURL:   fmt.Sprintf("http://%s:%d", gateway, port),
		MeshRole:     role,
		ClusterAgent: row.ClusterAgent,
	}, nil
}

// preAuthKeyTTL is how long a provisioned machine has to join. Minutes, not
// months: the machine redeems it seconds after being handed it, and the key
// travels in a command line that will outlive its usefulness in somebody's
// shell history.
const preAuthKeyTTL = time.Hour

// provisioningTokenTTL is how long an unexpiring request gets instead.
const provisioningTokenTTL = time.Hour

// RegisterWithProvisioningToken validates a single-use provisioning token and
// creates the node. On success it:
//   - stamps UsedAt on the token, in the same transaction as the node, so two
//     registrations racing with one token make one node
//   - generates a per-node secret (mnode-<hex>) and stores its hash on the node
//   - for a cluster agent's token, stores the agent's identity and points the
//     API's cluster at it (see registerClusterAgent)
//   - returns the new node and the plaintext node secret (shown once)
//
// agent is the cluster agent's identity, which only a ClusterAgent token
// carries and such a token always does.
func (s *NodeService) RegisterWithProvisioningToken(ctx context.Context, token, name, tailscaleIP string, meshRole db.MeshRole, nodeOS db.NodeOS, agent ...*ClusterAgentRegistration) (*db.Node, string, error) {
	var reg *ClusterAgentRegistration
	if len(agent) > 0 {
		reg = agent[0]
	}
	var row db.NodeProvisioningToken
	if err := s.db.WithContext(ctx).Where("token_hash = ?", hashToken(token)).First(&row).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, "", fmt.Errorf("invalid provisioning token")
		}
		return nil, "", err
	}
	if row.UsedAt != nil {
		return nil, "", fmt.Errorf("provisioning token already used")
	}
	if row.ExpiresAt != nil && time.Now().After(*row.ExpiresAt) {
		return nil, "", fmt.Errorf("provisioning token expired")
	}
	return s.registerWithRow(ctx, row, name, tailscaleIP, meshRole, nodeOS, reg)
}

// registerWithRow is RegisterWithProvisioningToken once the token is known.
func (s *NodeService) registerWithRow(ctx context.Context, row db.NodeProvisioningToken, name, tailscaleIP string, meshRole db.MeshRole, nodeOS db.NodeOS, reg *ClusterAgentRegistration) (*db.Node, string, error) {
	if err := s.checkClusterAgentRegistration(ctx, &row, reg, tailscaleIP); err != nil {
		return nil, "", err
	}
	// A token minted for a project, or for the network only, joins the network
	// only, whatever the machine asks: a cluster node is handed the cluster's
	// join token, which a member or a connected app must never get.
	if row.ProjectID != nil || row.MeshRole == db.MeshRoleMesh {
		if reg != nil || (meshRole != "" && meshRole != db.MeshRoleMesh) {
			return nil, "", ErrProjectJoinMeshOnly
		}
		meshRole = db.MeshRoleMesh
	}
	role, nodeOS, err := joinRole(meshRole, nodeOS)
	if err != nil {
		return nil, "", err
	}
	if reg != nil && nodeOS != db.NodeOSLinux {
		return nil, "", ErrNonLinuxClusterRole
	}

	secretRaw := make([]byte, 32)
	if _, err := rand.Read(secretRaw); err != nil {
		return nil, "", fmt.Errorf("generate node secret: %w", err)
	}
	nodeSecret := "mnode-" + hex.EncodeToString(secretRaw)

	var node *db.Node
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// The token is claimed first and conditionally: of two registrations
		// racing with it, the second finds it used and makes nothing.
		now := time.Now()
		claim := tx.Model(&db.NodeProvisioningToken{}).
			Where("id = ? AND used_at IS NULL", row.ID).
			Update("used_at", &now)
		if claim.Error != nil {
			return claim.Error
		}
		if claim.RowsAffected != 1 {
			return fmt.Errorf("provisioning token already used")
		}
		inTx := *s
		inTx.db = tx
		k3sRole := db.K3sRoleAgent
		if reg != nil {
			// The agent's node holds the cluster's server, which is never
			// removed through the API.
			k3sRole = db.K3sRoleServer
		}
		var n *db.Node
		if reg != nil {
			// The same machine registering again after its agent was revoked
			// keeps its node: a second record would hold the cluster's server
			// too, and could never be removed.
			var prev db.Node
			err := tx.Where("organization_id = ? AND tailscale_ip = ? AND k3s_role = ? AND cluster_agent_cert = ''",
				row.OrganizationID, tailscaleIP, db.K3sRoleServer).First(&prev).Error
			switch {
			case err == nil:
				if err := tx.Model(&prev).Update("name", name).Error; err != nil {
					return err
				}
				prev.Name = name
				n = &prev
			case !errors.Is(err, gorm.ErrRecordNotFound):
				return err
			}
		}
		if n == nil {
			if err := checkMachineLimit(ctx, tx, s.limits, row.OrganizationID, role); err != nil {
				return err
			}
			if row.ProjectID != nil {
				if err := checkProjectQuota(ctx, tx, *row.ProjectID, QuotaComputer, 0); err != nil {
					return err
				}
			}
			created, err := inTx.Register(ctx, row.OrganizationID, name, tailscaleIP, k3sRole)
			if err != nil {
				return err
			}
			n = created
		}
		updates := map[string]any{
			"mesh_role":        role,
			"os":               nodeOS,
			"node_secret_hash": hashToken(nodeSecret),
		}
		// The machine is whoever minted the token's.
		if row.CreatedBy != nil {
			updates["owner_id"] = *row.CreatedBy
		}
		if row.ProjectID != nil {
			updates["project_id"] = *row.ProjectID
		}
		// A machine that joined by itself waits for an admin to look at it.
		// A cluster agent's node is the edge an operator set up on purpose.
		if reg == nil {
			updates["needs_review"] = true
		}
		if reg != nil {
			// A server node is seeded as the local gateway, which reaches
			// Headscale over loopback; this one joined from elsewhere.
			if s.domains != nil {
				updates["control_url"] = s.domains.PlatformURL(ctx, row.OrganizationID, "headscale")
			}
			updates["cluster_agent_cert"] = reg.CertPEM
			updates["cluster_agent_token"] = db.EncryptedString(reg.Token)
			updates["cluster_agent_port"] = reg.Port
		}
		if err := tx.Model(n).Updates(updates).Error; err != nil {
			if reg != nil && isUniqueViolation(err) {
				return ErrClusterAgentRegistered
			}
			return err
		}
		node = n
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	node.MeshRole, node.OS, node.OwnerID, node.ProjectID = role, nodeOS, row.CreatedBy, row.ProjectID
	if reg == nil {
		node.NeedsReview = true
		s.announceJoin(ctx, node)
	}
	if reg != nil {
		node.ClusterAgentCert, node.ClusterAgentToken, node.ClusterAgentPort = reg.CertPEM, db.EncryptedString(reg.Token), reg.Port
		if err := s.attachClusterAgent(ctx, node); err != nil {
			return nil, "", err
		}
	}
	return node, nodeSecret, nil
}

// ValidateNodeSecret checks that the given secret matches the hash stored on
// the node. Returns nil on success, an error if the secret is wrong or the node
// has no secret (registered via legacy mreg token).
func (s *NodeService) ValidateNodeSecret(ctx context.Context, nodeID uuid.UUID, secret string) error {
	hash := hashToken(secret)
	var node db.Node
	err := s.db.WithContext(ctx).
		Where("id = ? AND node_secret_hash = ?", nodeID, hash).
		First(&node).Error
	if err == gorm.ErrRecordNotFound {
		return fmt.Errorf("invalid node secret")
	}
	return err
}
