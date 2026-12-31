package db

import (
	"time"

	"github.com/google/uuid"
)

// ---------------------------------------------------------------------------
// Enums
// ---------------------------------------------------------------------------

type MemberRole string

const (
	RoleOwner  MemberRole = "owner"
	RoleAdmin  MemberRole = "admin"
	RoleMember MemberRole = "member"
)

// UserType discriminates human users from machine (agent) principals. Agents
// share the users table and the entire membership/permission model - they differ
// only in authentication (token, not email+password). See AgentToken.
type UserType string

const (
	UserHuman UserType = "human"
	UserAgent UserType = "agent"
)

type NodeStatus string

const (
	NodeOnline  NodeStatus = "online"
	NodeOffline NodeStatus = "offline"
)

type K3sRole string

const (
	K3sRoleServer K3sRole = "server"
	K3sRoleAgent  K3sRole = "agent"
)

// MeshRole controls which workloads are scheduled on a node via k8s labels/taints,
// or, for MeshRoleMesh, that the node is not in the cluster at all.
type MeshRole string

const (
	// MeshRoleWorkloadBuilder (default) - accepts both customer workloads and build jobs.
	MeshRoleWorkloadBuilder MeshRole = "workload_builder"
	// MeshRoleWorkload - customer workloads only, no build jobs.
	MeshRoleWorkload MeshRole = "workload"
	// MeshRoleBuilder - build jobs only; tainted so customer workloads can't land here.
	MeshRoleBuilder MeshRole = "builder"
	// MeshRoleMesh: on the mesh, not in the cluster. Nothing is scheduled on it,
	// and routes reach its ports over the mesh. Chosen at install, which then
	// never installs K3s.
	MeshRoleMesh MeshRole = "mesh"
)

// NodeOS is the operating system a node runs. Only Linux can be in the K3s
// cluster; a Windows or macOS machine joins as a mesh-only node, reached by
// routes over the mesh.
type NodeOS string

const (
	NodeOSLinux   NodeOS = "linux"
	NodeOSDarwin  NodeOS = "darwin"
	NodeOSWindows NodeOS = "windows"
	NodeOSPhone   NodeOS = "phone" // Android or iPhone, with the Tailscale app
)

// PreviewEnvLevel is the EnvLevel of every preview, below any level of a chain.
const PreviewEnvLevel = 1000

// PreviewSettings turns pull request previews on for a project. No row is off.
type PreviewSettings struct {
	Base
	ProjectID uuid.UUID `gorm:"type:uuid;not null;uniqueIndex" json:"project_id"`
	// BaseLevelID is the level previews copy, and borrow the rest from. With
	// the level gone, previews are off.
	BaseLevelID uuid.UUID `gorm:"type:uuid;not null;index" json:"base_level_id"`
	// MaxActive is how many previews run at once; IdleDays is how long one
	// stays with nothing happening on its pull request.
	MaxActive int `gorm:"not null;default:5" json:"max_active"`
	IdleDays  int `gorm:"not null;default:7" json:"idle_days"`
	// UseProductionDatabase lets previews use a database of production's. Off,
	// a preview gets an empty one of its own instead.
	UseProductionDatabase bool `gorm:"not null;default:false" json:"use_production_database"`
	// CommentsOff stops the comment each preview keeps on its pull request.
	CommentsOff bool `gorm:"not null;default:false" json:"comments_off"`
	// CommentsRefused is the connection that was not allowed to write one, a
	// GitHub App by its slug and any other by its name; empty when none was
	// refused. CommentsRefusedBy is its provider.
	CommentsRefused   string `gorm:"not null;default:''" json:"comments_refused,omitempty"`
	CommentsRefusedBy string `gorm:"type:varchar(15);not null;default:''" json:"comments_refused_by,omitempty"`
	// LastError is why the last check of the pull requests failed; empty when
	// it did not.
	LastError string     `gorm:"type:text;not null;default:''" json:"last_error,omitempty"`
	CheckedAt *time.Time `json:"checked_at,omitempty"`

	Project   Project `gorm:"foreignKey:ProjectID;constraint:OnDelete:CASCADE"   json:"-"`
	BaseLevel Project `gorm:"foreignKey:BaseLevelID;constraint:OnDelete:CASCADE" json:"-"`
}

func (PreviewSettings) TableName() string { return "preview_settings" }

// PreviewStatus is where a pull request's preview stands.
type PreviewStatus string

const (
	PreviewLive    PreviewStatus = "live"    // it has a level, whose services say the rest
	PreviewWaiting PreviewStatus = "waiting" // as many as allowed run already
	PreviewIdle    PreviewStatus = "idle"    // removed: nothing happened on the pull request for a while
	PreviewRemoved PreviewStatus = "removed" // removed by a person, until the next push
	PreviewFailed  PreviewStatus = "failed"  // it could not be made; Error says why
)

// PreviewCopy is what a preview remembers of a service it copied.
type PreviewCopy struct {
	// Definition is a hash of what the copy was made from: another one now
	// means the original has changed since.
	Definition string `json:"definition"`
	// Commit is the one last sent to build for it.
	Commit string `json:"commit,omitempty"`
}

// Preview is an open pull request of a project's repository, and the level
// that runs it. The row goes when the pull request closes.
type Preview struct {
	Base
	ProjectID        uuid.UUID     `gorm:"type:uuid;not null;uniqueIndex:idx_preview_pull" json:"project_id"`
	GitIntegrationID uuid.UUID     `gorm:"type:uuid;not null;index"                        json:"git_integration_id"`
	Repo             string        `gorm:"not null;uniqueIndex:idx_preview_pull"           json:"repo"`
	Number           int           `gorm:"not null;uniqueIndex:idx_preview_pull"           json:"number"`
	Title            string        `gorm:"not null;default:''"                             json:"title"`
	URL              string        `gorm:"not null;default:''"                             json:"url"`
	Branch           string        `gorm:"not null;default:''"                             json:"branch"`
	Status           PreviewStatus `gorm:"type:varchar(10);not null"                       json:"status"`
	Error            string        `gorm:"type:text;not null;default:''"                   json:"error,omitempty"`
	// Commit is the pull request's newest commit, and DeployedCommit the one
	// last sent to build.
	Commit         string     `gorm:"not null;default:''" json:"commit"`
	DeployedCommit string     `gorm:"not null;default:''" json:"deployed_commit"`
	LevelID        *uuid.UUID `gorm:"type:uuid;index"     json:"level_id,omitempty"`
	// Copies are the services copied into the level, by lineage.
	Copies         map[string]PreviewCopy `gorm:"serializer:json;type:jsonb" json:"-"`
	LastActivityAt time.Time              `gorm:"not null"            json:"last_activity_at"`
	// CommentID is the comment kept on the pull request, 0 for none yet,
	// CommentBody what it last said and CommentedAt when.
	CommentID   int64      `gorm:"not null;default:0"            json:"-"`
	CommentBody string     `gorm:"type:text;not null;default:''" json:"-"`
	CommentedAt *time.Time `json:"-"`

	Project        Project        `gorm:"foreignKey:ProjectID;constraint:OnDelete:CASCADE"        json:"-"`
	Level          *Project       `gorm:"foreignKey:LevelID;constraint:OnDelete:SET NULL"         json:"-"`
	GitIntegration GitIntegration `gorm:"foreignKey:GitIntegrationID;constraint:OnDelete:CASCADE" json:"-"`
}

// PromotionGroup is a set of services that move up a project's environment
// levels together, along a path of their own. Path lists the levels' project
// IDs from the one the group enters at (the only one that builds) up to
// production. A level the path skips has none of the group's services, and
// uses them from the level above. ProjectID is the production project.
type PromotionGroup struct {
	Base
	ProjectID uuid.UUID   `gorm:"type:uuid;not null;index" json:"project_id"`
	Name      string      `gorm:"not null"                 json:"name"`
	Path      StringArray `gorm:"type:jsonb;not null;default:'[]'" json:"path"`
	// Single marks a group made by copying one service into a level, rather
	// than one an operator put together. Adding the service to another group
	// merges it away.
	Single bool `gorm:"not null;default:false" json:"single"`
}

// PromotionGroupMember puts one service lineage in a group. A lineage is in
// at most one group of its project.
type PromotionGroupMember struct {
	Base
	GroupID   uuid.UUID `gorm:"type:uuid;not null;index"       json:"group_id"`
	ProjectID uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:idx_group_member_lineage" json:"project_id"`
	LineageID uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:idx_group_member_lineage" json:"lineage_id"`
}

type ServiceType string

const (
	ServiceTypeApplication ServiceType = "application"
	ServiceTypeDatabase    ServiceType = "database"
)

type ServiceStatus string

const (
	ServiceDeploying ServiceStatus = "deploying"
	ServiceRunning   ServiceStatus = "running"
	ServiceStopped   ServiceStatus = "stopped"
	ServiceFailed    ServiceStatus = "failed"
	// ServiceCompleted is a service that runs once (RunOnce) and whose last
	// run finished successfully.
	ServiceCompleted ServiceStatus = "completed"
)

// DefaultImageRetention is how many images a service keeps for rollback
// when it limits them, as a service made on its own does from the start.
const DefaultImageRetention = 3

type BuilderType string

const (
	BuilderRailpack   BuilderType = "railpack"
	BuilderDockerfile BuilderType = "dockerfile"
	BuilderImage      BuilderType = "image"
)

// Builder is the builder a saved or requested name means. Nixpacks was
// retired for Railpack, its successor, which reads the same projects; a
// client or a stack file that still names it gets Railpack, and "" means the
// default, Railpack too.
func Builder(name BuilderType) BuilderType {
	if name == "" || name == "nixpacks" {
		return BuilderRailpack
	}
	return name
}

type DatabaseEngine string

const (
	DatabasePostgres   DatabaseEngine = "postgres"
	DatabaseMySQL      DatabaseEngine = "mysql"
	DatabaseRedis      DatabaseEngine = "redis"
	DatabaseMongoDB    DatabaseEngine = "mongodb"
	DatabaseDragonfly  DatabaseEngine = "dragonfly"
	DatabaseClickHouse DatabaseEngine = "clickhouse"
)

type DeploymentStatus string

const (
	DeploymentPending   DeploymentStatus = "pending"
	DeploymentBuilding  DeploymentStatus = "building"
	DeploymentDeploying DeploymentStatus = "deploying"
	DeploymentRunning   DeploymentStatus = "running"
	DeploymentSuccess   DeploymentStatus = "success"
	DeploymentFailed    DeploymentStatus = "failed"
)

type BackupStatus string

const (
	BackupPending BackupStatus = "pending"
	BackupRunning BackupStatus = "running"
	BackupSuccess BackupStatus = "success"
	BackupFailed  BackupStatus = "failed"
	// BackupSkipped is a run that had nothing to do: the database was stopped
	// when its schedule came round. Not a failure - nobody is paged for it,
	// and the schedule moves on to its next occurrence.
	BackupSkipped BackupStatus = "skipped"
)

type JobStatus string

const (
	JobStatusIdle    JobStatus = "idle" // cron job waiting for next fire
	JobStatusPending JobStatus = "pending"
	JobStatusRunning JobStatus = "running"
	JobStatusSuccess JobStatus = "success"
	JobStatusFailed  JobStatus = "failed"
)

type ConcurrencyPolicy string

const (
	ConcurrencyAllow   ConcurrencyPolicy = "Allow"   // run concurrently
	ConcurrencyForbid  ConcurrencyPolicy = "Forbid"  // skip if previous still running
	ConcurrencyReplace ConcurrencyPolicy = "Replace" // cancel previous, start new
)

type NotificationChannelType string

const (
	NotificationSlack   NotificationChannelType = "slack"
	NotificationDiscord NotificationChannelType = "discord"
	NotificationEmail   NotificationChannelType = "email"
	NotificationWebhook NotificationChannelType = "webhook"
)

type StorageProvider string

const (
	StorageS3    StorageProvider = "s3"
	StorageR2    StorageProvider = "r2"
	StorageMinio StorageProvider = "minio"
	StorageB2    StorageProvider = "b2"
)

type RegistryProvider string

const (
	RegistryGHCR      RegistryProvider = "ghcr"
	RegistryDockerHub RegistryProvider = "dockerhub"
	RegistryECR       RegistryProvider = "ecr"
	RegistryGCR       RegistryProvider = "gcr"
	RegistryCustom    RegistryProvider = "custom"
	RegistryBuiltin   RegistryProvider = "builtin" // self-hosted registry:2 on gateway
)

type TemplateCategory string

const (
	TemplateCategoryDatabase    TemplateCategory = "database"
	TemplateCategoryCMS         TemplateCategory = "cms"
	TemplateCategoryAnalytics   TemplateCategory = "analytics"
	TemplateCategoryQueue       TemplateCategory = "queue"
	TemplateCategoryMonitoring  TemplateCategory = "monitoring"
	TemplateCategoryApplication TemplateCategory = "application"
)

type StackStatus string

const (
	StackIdle     StackStatus = "idle"
	StackApplying StackStatus = "applying"
	StackFailed   StackStatus = "failed"
	// StackDestroyed means the stack's services were torn down while the stack
	// and its spec were kept. Applying again recreates them.
	StackDestroyed StackStatus = "destroyed"
	// StackRunning means the stack's services are up. Rolled up from them
	// rather than written by apply: apply finishing only means the records were
	// reconciled, and a stack that is serving traffic should not read the same
	// as one that was never applied.
	StackRunning StackStatus = "running"
)

type ResourceType string

const (
	ResourceProject ResourceType = "project"
	ResourceService ResourceType = "service"
	ResourceStack   ResourceType = "stack"
	ResourceJob     ResourceType = "job"
	ResourceRoute   ResourceType = "route"
	// ResourceProduction is what is in a project's production level, apart from
	// the project and its other levels. Production being the project's own row,
	// a grant on ResourceProject cannot say it. A version without it ignores
	// such a grant.
	ResourceProduction ResourceType = "production"
)

type ResourceAction string

const (
	ActionView   ResourceAction = "view"
	ActionDeploy ResourceAction = "deploy"
	ActionCreate ResourceAction = "create"
	ActionUpdate ResourceAction = "update"
	ActionDelete ResourceAction = "delete"
)

type RouteZone string

const (
	RouteZonePublic   RouteZone = "public"
	RouteZoneInternal RouteZone = "internal"
	RouteZonePreview  RouteZone = "preview"
)

// ---------------------------------------------------------------------------
// Base
// ---------------------------------------------------------------------------

type Base struct {
	ID        uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// ---------------------------------------------------------------------------
// Identity & Access
// ---------------------------------------------------------------------------

type User struct {
	Base
	Username string `gorm:"uniqueIndex;not null" json:"username"`
	// Email is unique among human users only. Agents (Kind == UserAgent) carry an
	// empty email; the uniqueness constraint is a partial index (WHERE email <> '')
	// applied in applyConstraints, so many agents may share the empty value.
	Email       string          `gorm:"index"                  json:"email"`
	Password    string          `json:"-"`
	TOTPSecret  EncryptedString `gorm:"type:text"              json:"-"`
	TOTPEnabled bool            `gorm:"not null;default:false" json:"totp_enabled"`
	// TOTPLastStep is the 30-second step of the last authenticator code used:
	// that code and those before it are refused.
	TOTPLastStep int64 `gorm:"not null;default:0" json:"-"`
	// Kind discriminates human users from agent (machine) principals.
	Kind UserType `gorm:"type:varchar(10);not null;default:'human'" json:"kind"`
}

// AgentToken is a bearer credential authenticating an agent principal. One agent
// (a users row with Kind == UserAgent) may hold many tokens to support rotation.
// The plaintext (format: magt-<hex>) is shown once at creation and never stored -
// only its SHA-256 hash is persisted, so the token is unrecoverable if lost.
type AgentToken struct {
	Base
	AgentID     uuid.UUID  `gorm:"type:uuid;not null;index"  json:"agent_id"`     // the agent's users.id
	Name        string     `gorm:"not null"                  json:"name"`         // human label, e.g. "lovable-prod"
	TokenHash   string     `gorm:"not null;uniqueIndex"      json:"-"`            // sha-256 hex of the token
	TokenPrefix string     `gorm:"not null"                  json:"token_prefix"` // display, e.g. "magt-a1b2…"
	LastUsedAt  *time.Time `                                 json:"last_used_at,omitempty"`
	ExpiresAt   *time.Time `                                 json:"expires_at,omitempty"`
	RevokedAt   *time.Time `                                 json:"revoked_at,omitempty"`
	CreatedBy   uuid.UUID  `gorm:"type:uuid;not null"        json:"created_by"` // the human who minted it

	Agent User `gorm:"foreignKey:AgentID" json:"-"`
}

func (AgentToken) TableName() string { return "agent_tokens" }

// CLI login states. A login is pending until someone signed in to the console
// approves or denies it; an approved one is collected once, by the CLI that
// started it, which is when its token is made.
const (
	CLILoginPending   = "pending"
	CLILoginApproved  = "approved"
	CLILoginDenied    = "denied"
	CLILoginCollected = "collected"
)

// CLILogin is a CLI waiting for a person to approve it in a browser: OAuth's
// device flow. The CLI holds the device code and polls with it; the person
// sees the user code on both the terminal and the approval page, which is what
// stops them approving a terminal that is not theirs. Only the device code's
// hash is kept.
type CLILogin struct {
	Base
	DeviceCodeHash string     `gorm:"not null;uniqueIndex"                         json:"-"`
	UserCode       string     `gorm:"not null;uniqueIndex"                         json:"user_code"`
	Host           string     `gorm:"not null"                                     json:"host"` // the machine's name, as its CLI gave it
	Door           string     `gorm:"not null;default:'console'"                   json:"door"` // the console name it is approved at
	Status         string     `gorm:"type:varchar(10);not null;default:'pending'" json:"status"`
	UserID         *uuid.UUID `gorm:"type:uuid"                                    json:"-"` // who approved or denied it
	ExpiresAt      time.Time  `gorm:"not null;index"                               json:"expires_at"`
}

func (CLILogin) TableName() string { return "cli_logins" }

// SignInLink is a one-time way into the console for one person, made by
// whoever holds the installation's sign-in link key (SIGN_IN_LINK_KEY): an
// operator handing someone a signed-in console, as Cloud's account plane does
// when its Open button opens a workspace. Only the token's hash is kept; it is
// spent once, within minutes.
type SignInLink struct {
	Base
	UserID    uuid.UUID  `gorm:"type:uuid;not null;index" json:"-"`
	TokenHash string     `gorm:"not null;uniqueIndex"     json:"-"`
	ExpiresAt time.Time  `gorm:"not null;index"           json:"expires_at"`
	UsedAt    *time.Time `json:"used_at,omitempty"`
}

func (SignInLink) TableName() string { return "sign_in_links" }

// CLIToken is a CLI's credential (format: mcli-<hex>), made when an approved
// login is collected. It acts as the person who approved it, with their
// permissions. Only its SHA-256 hash is kept. It lapses after a while unused
// (service.CLITokenIdle) and is revoked by its owner or by logging out.
type CLIToken struct {
	Base
	UserID      uuid.UUID  `gorm:"type:uuid;not null;index" json:"-"`
	Host        string     `gorm:"not null"                 json:"host"`
	TokenHash   string     `gorm:"not null;uniqueIndex"     json:"-"`
	TokenPrefix string     `gorm:"not null"                 json:"token_prefix"`
	LastUsedAt  *time.Time `                                json:"last_used_at,omitempty"`
	RevokedAt   *time.Time `                                json:"revoked_at,omitempty"`
	// ReauthAt is when its person last confirmed it was them through it: empty,
	// never, as approving a CLI does not count.
	ReauthAt *time.Time `json:"-"`

	User User `gorm:"foreignKey:UserID;constraint:OnDelete:CASCADE" json:"-"`
}

func (CLIToken) TableName() string { return "cli_tokens" }

// ConsoleSession is one sign-in to the console. The token the browser holds
// names its row (the sid claim), and only a row that is still live makes the
// token good: a session can be ended from anywhere, which a signed token alone
// cannot be. Nothing secret is stored; the token is signed.
type ConsoleSession struct {
	Base
	UserID     uuid.UUID  `gorm:"type:uuid;not null;index" json:"-"`
	UserAgent  string     `gorm:"not null;default:''"      json:"user_agent"`
	IP         string     `gorm:"not null;default:''"      json:"ip"`
	LastSeenAt time.Time  `gorm:"not null"                 json:"last_seen_at"`
	ExpiresAt  time.Time  `gorm:"not null;index"           json:"expires_at"`
	RevokedAt  *time.Time `                                json:"revoked_at,omitempty"`
	// ReauthAt is when the person last confirmed it was them on this sign-in,
	// for the actions that ask again (service.ReauthWindow). Empty, the sign-in
	// itself counts; the Unix epoch marks an app's session, which never does.
	ReauthAt *time.Time `json:"-"`

	User User `gorm:"foreignKey:UserID;constraint:OnDelete:CASCADE" json:"-"`
}

func (ConsoleSession) TableName() string { return "console_sessions" }

// OAuthClient is an application that registered itself to connect over MCP
// (OAuth dynamic client registration): Claude, an editor, any MCP client.
// Registering grants nothing; a person signed in to the console still has to
// approve each connection. A public client proves itself with PKCE alone; one
// that asked for a secret also holds one, of which only the hash is kept.
type OAuthClient struct {
	Base
	ClientID     string `gorm:"not null;uniqueIndex" json:"client_id"`
	ClientName   string `gorm:"not null;default:''"  json:"client_name"`
	SecretHash   string `gorm:"not null;default:''"  json:"-"`
	RedirectURIs string `gorm:"type:text;not null"   json:"-"` // JSON array
}

func (OAuthClient) TableName() string { return "oauth_clients" }

// OAuthGrant is one approved connection: a person signed in to the console let
// a client act, in one organisation, as themselves or as one of its agents
// (PrincipalID). ClientName is kept as it was approved, so a client renaming
// itself cannot rewrite what was agreed to. Revoking sets RevokedAt; the row
// stays as the record of who could do what, and until when.
type OAuthGrant struct {
	Base
	OrganizationID uuid.UUID  `gorm:"type:uuid;not null;index" json:"organization_id"`
	ApprovedBy     uuid.UUID  `gorm:"type:uuid;not null;index" json:"approved_by"`
	PrincipalID    uuid.UUID  `gorm:"type:uuid;not null;index" json:"principal_id"`
	ClientRef      uuid.UUID  `gorm:"type:uuid;not null;index" json:"-"`
	ClientName     string     `gorm:"not null"                 json:"client_name"`
	LastUsedAt     *time.Time `                                json:"last_used_at,omitempty"`
	RevokedAt      *time.Time `                                json:"revoked_at,omitempty"`

	Client    OAuthClient `gorm:"foreignKey:ClientRef;constraint:OnDelete:CASCADE"  json:"-"`
	Principal User        `gorm:"foreignKey:PrincipalID;constraint:OnDelete:CASCADE" json:"-"`
}

func (OAuthGrant) TableName() string { return "oauth_grants" }

// OAuthCode is an authorization code: single use, short-lived, bound to the
// redirect URI it was issued for and to the client's PKCE challenge.
type OAuthCode struct {
	Base
	GrantID       uuid.UUID  `gorm:"type:uuid;not null;index" json:"-"`
	CodeHash      string     `gorm:"not null;uniqueIndex"     json:"-"`
	RedirectURI   string     `gorm:"not null"                 json:"-"`
	CodeChallenge string     `gorm:"not null"                 json:"-"`
	ExpiresAt     time.Time  `gorm:"not null"                 json:"-"`
	UsedAt        *time.Time `                                json:"-"`

	Grant OAuthGrant `gorm:"foreignKey:GrantID;constraint:OnDelete:CASCADE" json:"-"`
}

func (OAuthCode) TableName() string { return "oauth_codes" }

// OAuth token kinds: an access token (moat-) opens /mcp for a short while; a
// refresh token (mort-) is traded for a new pair, once.
const (
	OAuthAccess  = "access"
	OAuthRefresh = "refresh"
)

// OAuthToken is a token issued under a grant. Only its hash is kept.
type OAuthToken struct {
	Base
	GrantID   uuid.UUID  `gorm:"type:uuid;not null;index"        json:"-"`
	Kind      string     `gorm:"type:varchar(10);not null"       json:"-"`
	TokenHash string     `gorm:"not null;uniqueIndex"            json:"-"`
	ExpiresAt time.Time  `gorm:"not null"                        json:"-"`
	UsedAt    *time.Time `                                       json:"-"` // a refresh token, when traded
	RevokedAt *time.Time `                                       json:"-"`

	Grant OAuthGrant `gorm:"foreignKey:GrantID;constraint:OnDelete:CASCADE" json:"-"`
}

func (OAuthToken) TableName() string { return "oauth_tokens" }

// InstalledLicense holds the Enterprise license token pasted by an admin.
// At most one row exists per install - licenses are install-scoped for
// self-hosted (Cloud uses org.plan instead, via a different Entitlements
// implementation). The token is a signed, non-secret `mlic-` string verified
// offline against an embedded public key, so it is stored as-is rather than
// encrypted: nothing in it is confidential and the signature is what matters.
type InstalledLicense struct {
	Base
	Token       string    `gorm:"not null"          json:"-"`
	ActivatedBy uuid.UUID `gorm:"type:uuid;not null" json:"activated_by"`
}

func (InstalledLicense) TableName() string { return "installed_licenses" }

// FleetLink is this install's link to an account plane (Meshploy Cloud, or a
// fleet console that speaks packages/fleet). At most one row: an install is
// linked to one account plane at a time. The install dials out over it, so
// the row holds this install's own key, never a credential of the account
// plane's.
type FleetLink struct {
	Base
	// ConnectURL is the account plane's connector, from the link token.
	ConnectURL string `gorm:"not null" json:"connect_url"`
	// LinkID is the account plane's name for this link.
	LinkID string `gorm:"not null" json:"link_id"`
	// Account is who the install is linked to, as the account plane named it.
	Account string `gorm:"not null;default:''" json:"account"`
	// PrivateKey is this install's Ed25519 key, base64; the account plane holds
	// its public half.
	PrivateKey EncryptedString `gorm:"type:text;not null" json:"-"`
	// CloudKey is the account plane's Ed25519 public key, base64, pinned at
	// enrolment.
	CloudKey string `gorm:"not null" json:"-"`
	// Report is the owner's switch: while on, the install reports its state.
	// Off, the link stands and nothing about the install is sent.
	Report     bool      `gorm:"not null;default:true" json:"report"`
	EnrolledBy uuid.UUID `gorm:"type:uuid;not null" json:"enrolled_by"`
	// ConnectedAt is when the connection last came up; LastError why it last
	// failed, cleared once it is up.
	ConnectedAt *time.Time `json:"connected_at"`
	LastError   string     `gorm:"not null;default:''" json:"last_error"`
	// AppURL is the account plane's web address, where a person approves
	// agent apps acting as them.
	AppURL string `gorm:"not null;default:''" json:"app_url"`
	// AgentApps is the owner's second switch: while on, a person here who
	// linked their account lets the agent apps they approved there act as
	// them, through the account plane. Off by default.
	AgentApps bool `gorm:"not null;default:false" json:"agent_apps"`
	// Managed: the account plane runs this install for its people (a Meshploy
	// Cloud workspace). Its calls name their person by verified email, and
	// agent apps are on from enrolment.
	Managed bool `gorm:"not null;default:false" json:"managed"`
}

func (FleetLink) TableName() string { return "fleet_links" }

// FleetPerson is one person here whose account on the account plane may act
// as them: they linked it themselves, from their own Account page, and
// approved it there. Agent apps that account allows act as this user, with
// exactly their permissions.
type FleetPerson struct {
	Base
	UserID uuid.UUID `gorm:"type:uuid;not null;uniqueIndex" json:"user_id"`
	// Account is the account plane's id of the account; Email names it.
	Account string `gorm:"not null;uniqueIndex" json:"account"`
	Email   string `gorm:"not null;default:''" json:"email"`

	User User `gorm:"foreignKey:UserID;constraint:OnDelete:CASCADE" json:"-"`
}

func (FleetPerson) TableName() string { return "fleet_people" }

// FleetCall records one call an agent app made here through the account
// plane: which app, acting as whom, what it asked and how it was answered.
type FleetCall struct {
	ID     uuid.UUID  `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	At     time.Time  `gorm:"not null;index" json:"at"`
	UserID *uuid.UUID `gorm:"type:uuid;index" json:"user_id,omitempty"`
	App    string     `gorm:"not null;default:''" json:"app"`
	Method string     `gorm:"not null" json:"method"`
	Path   string     `gorm:"not null" json:"path"`
	Status int        `gorm:"not null" json:"status"`
	// Refused says why the call was not run, when it was not.
	Refused string `gorm:"not null;default:''" json:"refused,omitempty"`
}

func (FleetCall) TableName() string { return "fleet_calls" }

type TrustedDevice struct {
	Base
	UserID     uuid.UUID `gorm:"type:uuid;not null;index" json:"user_id"`
	TokenHash  string    `gorm:"not null"                 json:"-"`
	DeviceName string    `gorm:"not null;default:''"      json:"device_name"`
	ExpiresAt  time.Time `gorm:"not null"                 json:"expires_at"`
}

func (TrustedDevice) TableName() string { return "trusted_devices" }

// DismissedNotice records that a user has dismissed one of the console's
// advisory banners, so it stays dismissed across reloads and devices.
//
// Per-user rather than per-org: these are operator advisories about the gateway
// itself, and one operator dismissing an exposure notice should not hide it from
// the next person who signs in. Key is a stable slug ("host-exposure"), never a
// rendered message, so the copy can change without un-dismissing it.
type DismissedNotice struct {
	Base
	UserID uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:idx_notice_per_user" json:"user_id"`
	Key    string    `gorm:"not null;uniqueIndex:idx_notice_per_user"          json:"key"`
}

func (DismissedNotice) TableName() string { return "dismissed_notices" }

type RecoveryCode struct {
	Base
	UserID   uuid.UUID  `gorm:"type:uuid;not null;index" json:"user_id"`
	CodeHash string     `gorm:"not null"                 json:"-"`
	UsedAt   *time.Time `json:"used_at"`
}

func (RecoveryCode) TableName() string { return "recovery_codes" }

type Organization struct {
	Base
	Name string `gorm:"not null"             json:"name"`
	Slug string `gorm:"uniqueIndex;not null" json:"slug"`

	// Headscale preauth key - persisted encrypted so it survives page navigation.
	// Populated by CreateHeadscalePreAuthKey, auto-cleared on expiry by GetHeadscalePreAuthKey.
	HeadscalePreAuthKey       EncryptedString `gorm:"type:text" json:"-"`
	HeadscalePreAuthKeyExpiry *time.Time      `                 json:"-"`

	// NetworkIsolation closes each of the organization's project namespaces
	// to the rest of the cluster (see service.IsolationService). It governs
	// only traffic into its own projects, so one organization's choice never
	// opens or closes another's.
	NetworkIsolation bool `gorm:"not null;default:false" json:"network_isolation"`

	// SandboxNewProjects starts every project created in the organization
	// sandboxed, unless its creator says otherwise (see
	// service.SandboxService.NewProject). Existing projects keep their own.
	SandboxNewProjects bool `gorm:"not null;default:false" json:"sandbox_new_projects"`

	// MembersSharePublicly lets members share a port of their own machine on
	// the internet (`meshploy share --public`). Off, only owners and admins
	// do; sharing with named people on the mesh is always allowed.
	MembersSharePublicly bool `gorm:"not null;default:false" json:"members_share_publicly"`

	// MetricRetentionDays is how long its nodes' and services' metrics are
	// kept, one of MetricRetentionChoices; 0 is the default.
	MetricRetentionDays int `gorm:"not null;default:0" json:"metric_retention_days"`

	// RunnersEnabled and PreviewsEnabled turn on features not every workspace
	// uses (service.FeatureService). One in use is on.
	RunnersEnabled  bool `gorm:"not null;default:false" json:"runners_enabled"`
	PreviewsEnabled bool `gorm:"not null;default:false" json:"previews_enabled"`

	Members  []OrganizationMember `gorm:"foreignKey:OrganizationID;constraint:OnDelete:CASCADE" json:"-"`
	Projects []Project            `gorm:"foreignKey:OrganizationID;constraint:OnDelete:CASCADE" json:"-"`
	Nodes    []Node               `gorm:"foreignKey:OrganizationID;constraint:OnDelete:CASCADE" json:"-"`
}

type OrganizationMember struct {
	Base
	OrganizationID uuid.UUID  `gorm:"type:uuid;not null;index"                   json:"organization_id"`
	UserID         uuid.UUID  `gorm:"type:uuid;not null;index"                   json:"user_id"`
	Role           MemberRole `gorm:"type:varchar(10);not null;default:'member'" json:"role"`

	Organization Organization `gorm:"foreignKey:OrganizationID" json:"-"`
	User         User         `gorm:"foreignKey:UserID"         json:"-"`
}

func (OrganizationMember) TableName() string { return "organization_members" }

type ResourcePermission struct {
	Base
	OrganizationID uuid.UUID      `gorm:"type:uuid;not null;index"  json:"organization_id"`
	UserID         uuid.UUID      `gorm:"type:uuid;not null;index"  json:"user_id"`
	ResourceType   ResourceType   `gorm:"type:varchar(10);not null" json:"resource_type"`
	ResourceID     uuid.UUID      `gorm:"type:uuid;not null"        json:"resource_id"`
	Action         ResourceAction `gorm:"type:varchar(10);not null" json:"action"`
	// Source is where the grant comes from: empty for one given to this
	// person directly, else "<kind>:<id>" for one an edition derives from
	// something it manages and writes out for each person it covers. Every
	// check reads a grant the same way whatever its source; only its source
	// changes or removes a derived one.
	Source string `gorm:"type:varchar(80);not null;default:''" json:"source,omitempty"`

	Organization Organization `gorm:"foreignKey:OrganizationID" json:"-"`
	User         User         `gorm:"foreignKey:UserID"         json:"-"`
}

func (ResourcePermission) TableName() string { return "resource_permissions" }

// MeshReach is whether a member's machines may reach a granted resource on
// the mesh: its published ports, from the laptop or server they own. Being
// able to view a database in the console is not the same as connecting to it,
// so the two are separate. A row exists only once someone chose; without one
// the default applies (service.ReachesByDefault: databases off, everything
// else on). A choice on a service wins over its stack's, which wins over its
// project's.
type MeshReach struct {
	Base
	OrganizationID uuid.UUID    `gorm:"type:uuid;not null;index"                          json:"organization_id"`
	UserID         uuid.UUID    `gorm:"type:uuid;not null;uniqueIndex:idx_mesh_reach"      json:"user_id"`
	ResourceType   ResourceType `gorm:"type:varchar(20);not null;uniqueIndex:idx_mesh_reach" json:"resource_type"`
	ResourceID     uuid.UUID    `gorm:"type:uuid;not null;uniqueIndex:idx_mesh_reach"      json:"resource_id"`
	Reach          bool         `gorm:"not null"                                          json:"reach"`

	User User `gorm:"foreignKey:UserID;constraint:OnDelete:CASCADE" json:"-"`
}

func (MeshReach) TableName() string { return "mesh_reach" }

// MeshPolicyState is whether the mesh obeys its generated access policy, and
// how the last attempt to give Headscale a policy went. One row for the
// install (ID 1): Headscale serves every organisation's machines at once.
// Off, Headscale is given a policy letting every machine reach every other,
// as it was before there was a policy.
type MeshPolicyState struct {
	ID         int        `gorm:"primaryKey"                  json:"-"`
	Enforced   bool       `gorm:"not null;default:false"      json:"enforced"`
	EnforcedBy *uuid.UUID `gorm:"type:uuid"                   json:"enforced_by,omitempty"`
	ChangedAt  *time.Time `                                   json:"changed_at,omitempty"`
	// AppliedHash is the SHA-256 of the policy Headscale was last given, so an
	// unchanged policy is not set again.
	AppliedHash string     `gorm:"not null;default:''" json:"-"`
	AppliedAt   *time.Time `                           json:"applied_at,omitempty"`
	// LastError is why the last attempt failed; empty once one succeeds.
	LastError string `gorm:"not null;default:''" json:"last_error,omitempty"`
}

func (MeshPolicyState) TableName() string { return "mesh_policy_state" }

// Who a network rule lets through.
const (
	MeshRuleFromPerson  = "person"  // every machine the person owns
	MeshRuleFromMachine = "machine" // one machine
	MeshRuleFromAll     = "all"     // every machine of the organisation
)

// MeshRule is a network rule: for what is not a Meshploy resource, a machine
// and ports on it that a person, a machine or every machine of the
// organisation may reach. Grants on services, stacks and projects carry their
// own reach; these add to the generated policy and give no permission in the
// console.
type MeshRule struct {
	Base
	OrganizationID uuid.UUID  `gorm:"type:uuid;not null;index" json:"organization_id"`
	FromKind       string     `gorm:"type:varchar(10);not null" json:"from_kind"`
	FromID         *uuid.UUID `gorm:"type:uuid"                 json:"from_id,omitempty"` // the person or machine; nil for all
	ToNodeID       uuid.UUID  `gorm:"type:uuid;not null;index" json:"to_node_id"`
	// Ports is the ports reached, comma-separated; empty is every port.
	Ports     string     `gorm:"not null;default:''" json:"ports"`
	Note      string     `gorm:"not null;default:''" json:"note"`
	CreatedBy *uuid.UUID `gorm:"type:uuid"           json:"created_by,omitempty"`

	ToNode Node `gorm:"foreignKey:ToNodeID;constraint:OnDelete:CASCADE" json:"-"`
}

func (MeshRule) TableName() string { return "mesh_rules" }

// ---------------------------------------------------------------------------
// Projects & Infrastructure
// ---------------------------------------------------------------------------

type Project struct {
	Base
	OrganizationID uuid.UUID `gorm:"type:uuid;not null;index" json:"organization_id"`
	Name           string    `gorm:"not null"                 json:"name"`
	// Slug doubles as the K8s namespace name for this project.
	// Enforced pattern: ^[a-z0-9-]+$ (matches K8s namespace constraints).
	Slug string `gorm:"uniqueIndex;not null" json:"slug"`

	// Project-level env vars shared across all services (AES-256-GCM encrypted .env block).
	// Service-level env vars override these when the same key appears.
	EnvVars EncryptedString `gorm:"type:text" json:"-"`

	// Environment levels. A project is its own production level; each level
	// below it (staging, dev, ...) is a project row of its own, pointing at it
	// through ParentProjectID, with its own namespace - so everything that
	// scopes by project works inside a level unchanged. The console presents a
	// project and its levels as one project with a level switcher, and the
	// projects list shows only projects, never their levels.
	//
	// EnvLevel orders them: 0 is production, and each level below counts up.
	// Promotion moves a service up, from a higher number to a lower one.
	ParentProjectID *uuid.UUID `gorm:"type:uuid;index"                 json:"parent_project_id,omitempty"`
	EnvName         string     `gorm:"not null;default:'production'"   json:"env_name"`
	EnvLevel        int        `gorm:"not null;default:0"              json:"env_level"`

	// PreviewOf marks a pull request's preview: a level off to the side of the
	// chain, naming the level it copies. It borrows from that level and up, no
	// level borrows from it, and nothing is promoted out of it. Its EnvLevel
	// is PreviewEnvLevel, below every level of the chain.
	PreviewOf *uuid.UUID `gorm:"type:uuid;index" json:"preview_of,omitempty"`

	// PersonalOf marks a member's personal project, which holds what they
	// share from their own machines (shares are routes in it): made with
	// their first share, and shown in the projects list to them alone.
	PersonalOf *uuid.UUID `gorm:"type:uuid;index" json:"personal_of,omitempty"`

	// NetworkOpen exempts this project, or this level, from its
	// organization's network isolation: any pod in the cluster may reach it.
	NetworkOpen bool `gorm:"not null;default:false" json:"network_open"`

	// Sandboxed runs this project's, or this level's, pods on gVisor instead
	// of the host's kernel (see service.SandboxService). Builds are never
	// sandboxed.
	Sandboxed bool `gorm:"not null;default:false" json:"sandboxed"`

	// MembersSharePublicly lets the members who join their own computers to
	// this project share a port of one on the internet, at an address on the
	// project's domain. Set on the project itself, never a level. Off, only
	// owners and admins do, or, outside a pool, members wherever the
	// organization lets them (Organization.MembersSharePublicly).
	MembersSharePublicly bool `gorm:"not null;default:false" json:"members_share_publicly"`

	Organization Organization `gorm:"foreignKey:OrganizationID"                         json:"-"`
	Services     []Service    `gorm:"foreignKey:ProjectID;constraint:OnDelete:CASCADE"   json:"-"`
	Routes       []Route      `gorm:"foreignKey:ProjectID;constraint:OnDelete:CASCADE"   json:"-"`
	Jobs         []Job        `gorm:"foreignKey:ProjectID;constraint:OnDelete:CASCADE"   json:"-"`
}

// ---------------------------------------------------------------------------
// Variable Groups
// ---------------------------------------------------------------------------

// VariableGroup is a named collection of variables/secrets scoped to a project.
// system_managed groups are auto-created per service and updated on each deploy.
type VariableGroup struct {
	Base
	ProjectID     uuid.UUID  `gorm:"type:uuid;not null;index" json:"project_id"`
	ServiceID     *uuid.UUID `gorm:"type:uuid;index"          json:"service_id,omitempty"` // non-nil = system-managed
	Name          string     `gorm:"not null"                 json:"name"`
	Description   string     `gorm:"default:''"               json:"description"`
	SystemManaged bool       `gorm:"not null;default:false"   json:"system_managed"`

	Project  Project                `gorm:"foreignKey:ProjectID"                               json:"-"`
	Items    []VariableGroupItem    `gorm:"foreignKey:GroupID;constraint:OnDelete:CASCADE"     json:"items,omitempty"`
	Services []ServiceVariableGroup `gorm:"foreignKey:GroupID;constraint:OnDelete:CASCADE"     json:"-"`
}

func (VariableGroup) TableName() string { return "variable_groups" }

// VariableGroupItem is a single key-value entry within a group.
// All values are AES-256-GCM encrypted at rest.
// is_secret only controls UI display (masked vs. plain).
type VariableGroupItem struct {
	Base
	GroupID  uuid.UUID       `gorm:"type:uuid;not null;index" json:"group_id"`
	Key      string          `gorm:"not null"                 json:"key"`
	Value    EncryptedString `gorm:"type:text;not null"       json:"-"`
	IsSecret bool            `gorm:"not null;default:false"   json:"is_secret"`

	Group VariableGroup `gorm:"foreignKey:GroupID" json:"-"`
}

func (VariableGroupItem) TableName() string { return "variable_group_items" }

// ConfigFile is a file projected into a container at a path.
//
// For software configured by file rather than environment: Zot's auth block,
// nginx, Prometheus. Content is encrypted at rest and never serialised back
// out, like a variable group's values: it is usually htpasswd hashes, TLS keys
// and credentials.
type ConfigFile struct {
	Base
	ProjectID uuid.UUID `gorm:"type:uuid;not null;index" json:"project_id"`
	// StackID records the stack whose apply created this file, so the stack page
	// can show it and destroy can find it. SET NULL on stack delete, matching
	// services, volumes and routes.
	StackID *uuid.UUID `gorm:"type:uuid;index" json:"stack_id"`
	Name    string     `gorm:"not null"        json:"name"`
	// Path is where the file lands inside the container, e.g.
	// "/etc/zot/config.json". Absolute, and mounted by subPath so it sits beside
	// whatever the image already ships in that directory rather than replacing it.
	Path    string          `gorm:"not null" json:"path"`
	Content EncryptedString `gorm:"type:text" json:"-"`

	Project  Project             `gorm:"foreignKey:ProjectID"                           json:"-"`
	Services []ServiceConfigFile `gorm:"foreignKey:ConfigFileID;constraint:OnDelete:CASCADE" json:"-"`
}

func (ConfigFile) TableName() string { return "config_files" }

// ServiceConfigFile attaches a config file to a service. Many-to-many: one file
// can serve several services (a CA bundle, a shared snippet), and one service
// can mount several files.
type ServiceConfigFile struct {
	Base
	ServiceID    uuid.UUID `gorm:"type:uuid;not null;index" json:"service_id"`
	ConfigFileID uuid.UUID `gorm:"type:uuid;not null;index" json:"config_file_id"`

	Service Service    `gorm:"foreignKey:ServiceID;constraint:OnDelete:CASCADE"    json:"-"`
	File    ConfigFile `gorm:"foreignKey:ConfigFileID;constraint:OnDelete:CASCADE" json:"-"`
}

func (ServiceConfigFile) TableName() string { return "service_config_files" }

// Where a model's files come from.
const (
	ModelHuggingFace = "huggingface" // a repository there, at one commit
	ModelURL         = "url"         // files at https addresses
)

// Model is the files of a machine learning model, or any large files an app
// reads and never writes: named once in a project, downloaded to the machines
// whose services use it, and mounted read-only. Levels below use it too.
type Model struct {
	Base
	ProjectID uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:idx_model_name,priority:1" json:"project_id"`
	// StackID records the stack whose apply created it. SET NULL on stack
	// delete, like a config file.
	StackID *uuid.UUID `gorm:"type:uuid;index" json:"stack_id"`
	Name    string     `gorm:"not null;uniqueIndex:idx_model_name,priority:2" json:"name"`
	Source  string     `gorm:"type:varchar(20);not null" json:"source"`
	Repo    string     `gorm:"not null;default:''" json:"repo,omitempty"`
	// Revision is the commit the files are read at; a branch or a tag is
	// resolved to one when it is chosen, so what runs never changes by itself.
	Revision string `gorm:"not null;default:''" json:"revision,omitempty"`
	License  string `gorm:"not null;default:''" json:"license,omitempty"`
	// CredentialID is the token a gated or private repository is read with.
	CredentialID *uuid.UUID `gorm:"type:uuid;index" json:"credential_id"`
	// StorageGB is what the files may take. A download past it is stopped.
	StorageGB int `gorm:"not null;default:1" json:"storage_gb"`
	// SpecHash names this choice of files. A copy made for another is not
	// this model's any more.
	SpecHash string `gorm:"not null" json:"-"`

	Project Project     `gorm:"foreignKey:ProjectID;constraint:OnDelete:CASCADE" json:"-"`
	Files   []ModelFile `gorm:"foreignKey:ModelID;constraint:OnDelete:CASCADE"   json:"files,omitempty"`
}

func (Model) TableName() string { return "models" }

// ModelCredential is a saved Hugging Face token: one project's, its levels
// included, or with no project every project's of the organization.
type ModelCredential struct {
	Base
	OrganizationID uuid.UUID  `gorm:"type:uuid;not null;index" json:"organization_id"`
	ProjectID      *uuid.UUID `gorm:"type:uuid;index" json:"project_id"`
	Name           string     `gorm:"not null" json:"name"`
	// Account is whose token it is, as Hugging Face said when it was saved.
	Account string          `gorm:"not null;default:''" json:"account"`
	Token   EncryptedString `gorm:"type:text;not null" json:"-"`
}

func (ModelCredential) TableName() string { return "model_credentials" }

// How a file's checksum came to be known.
const (
	ChecksumPublisher = "publisher"      // the source lists it
	ChecksumGiven     = "given"          // whoever added the model gave it
	ChecksumFirst     = "first_download" // taken from the first download; later ones must match
)

// ModelFile is one file of a model.
type ModelFile struct {
	Base
	ModelID uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:idx_model_file,priority:1" json:"model_id"`
	Path    string    `gorm:"not null;uniqueIndex:idx_model_file,priority:2" json:"path"` // inside the model
	// URL is where a ModelURL file is. It can carry a signature that opens it.
	URL EncryptedString `gorm:"type:text;not null;default:''" json:"-"`
	// SizeBytes and SHA256 are empty until they are known.
	SizeBytes      int64  `gorm:"not null;default:0" json:"size_bytes"`
	SHA256         string `gorm:"column:sha256;not null;default:''" json:"sha256"`
	CheckedAgainst string `gorm:"not null;default:''" json:"checked_against,omitempty"`
}

func (ModelFile) TableName() string { return "model_files" }

// ServiceModel mounts a model in a service, read-only, at MountPath.
type ServiceModel struct {
	Base
	ServiceID uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:idx_service_model,priority:1" json:"service_id"`
	ModelID   uuid.UUID `gorm:"type:uuid;not null;index;uniqueIndex:idx_service_model,priority:2" json:"model_id"`
	MountPath string    `gorm:"not null" json:"mount_path"`

	Service Service `gorm:"foreignKey:ServiceID;constraint:OnDelete:CASCADE" json:"-"`
	Model   Model   `gorm:"foreignKey:ModelID;constraint:OnDelete:CASCADE"   json:"-"`
}

func (ServiceModel) TableName() string { return "service_models" }

// The states of a model's copy on a machine.
const (
	ModelDownloading = "downloading"
	ModelReady       = "ready"
	ModelFailed      = "failed"
)

// ModelCopy is a model's files on one machine, for the services of one
// project or level: storage belongs to a namespace, and is on one machine.
type ModelCopy struct {
	Base
	ModelID   uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:idx_model_copy,priority:1" json:"model_id"`
	SpecHash  string    `gorm:"not null;uniqueIndex:idx_model_copy,priority:2" json:"-"`
	ProjectID uuid.UUID `gorm:"type:uuid;not null;index;uniqueIndex:idx_model_copy,priority:3" json:"project_id"`
	NodeID    uuid.UUID `gorm:"type:uuid;not null;index;uniqueIndex:idx_model_copy,priority:4" json:"node_id"`
	ClaimName string    `gorm:"not null" json:"-"`
	// StorageGB is what this copy may take, whatever its model is changed to.
	StorageGB int    `gorm:"not null;default:0" json:"storage_gb"`
	Status    string `gorm:"type:varchar(15);not null" json:"status"`
	// Attempt numbers its downloads: each is a job of its own.
	Attempt int `gorm:"not null;default:1" json:"-"`
	// Recheck has the files on the machine hashed again.
	Recheck    bool      `gorm:"not null;default:false" json:"-"`
	BytesDone  int64     `gorm:"not null;default:0" json:"bytes_done"`
	BytesTotal int64     `gorm:"not null;default:0" json:"bytes_total"`
	Message    string    `gorm:"type:text;not null;default:''" json:"message,omitempty"`
	LastUsedAt time.Time `gorm:"not null" json:"last_used_at"`

	Model   Model   `gorm:"foreignKey:ModelID;constraint:OnDelete:CASCADE"   json:"-"`
	Project Project `gorm:"foreignKey:ProjectID;constraint:OnDelete:CASCADE" json:"-"`
	Node    Node    `gorm:"foreignKey:NodeID;constraint:OnDelete:CASCADE"    json:"-"`
}

func (ModelCopy) TableName() string { return "model_copies" }

// ModelAPI marks an app as made to run a model as an API, with the variable
// group that tells other apps how to call it.
type ModelAPI struct {
	Base
	ServiceID uuid.UUID  `gorm:"type:uuid;not null;uniqueIndex" json:"service_id"`
	ModelID   *uuid.UUID `gorm:"type:uuid;index" json:"model_id"`
	GroupID   *uuid.UUID `gorm:"type:uuid;index" json:"group_id"`
	// KeyChangedAt is set from a change of its key until the apps that call it
	// have been started again with the new one.
	KeyChangedAt *time.Time `json:"-"`

	Service Service        `gorm:"foreignKey:ServiceID;constraint:OnDelete:CASCADE" json:"-"`
	Model   *Model         `gorm:"foreignKey:ModelID;constraint:OnDelete:SET NULL"  json:"-"`
	Group   *VariableGroup `gorm:"foreignKey:GroupID;constraint:OnDelete:SET NULL"  json:"-"`
}

func (ModelAPI) TableName() string { return "model_apis" }

// ServiceVariableGroup is the join between a service and a variable group.
// All items in the group are injected as env vars on the next deploy.
type ServiceVariableGroup struct {
	Base
	ServiceID uuid.UUID `gorm:"type:uuid;not null;index" json:"service_id"`
	GroupID   uuid.UUID `gorm:"type:uuid;not null;index" json:"group_id"`

	Service Service       `gorm:"foreignKey:ServiceID;constraint:OnDelete:CASCADE" json:"-"`
	Group   VariableGroup `gorm:"foreignKey:GroupID;constraint:OnDelete:CASCADE"   json:"-"`
}

func (ServiceVariableGroup) TableName() string { return "service_variable_groups" }

// JobVariableGroup attaches a variable group to a job, the way
// ServiceVariableGroup does for a service.
//
// A separate table rather than one polymorphic attachment: the rows are the
// same shape, but moving the live ones to gain nothing but tidiness is a
// migration with no behaviour behind it.
type JobVariableGroup struct {
	Base
	JobID   uuid.UUID `gorm:"type:uuid;not null;index" json:"job_id"`
	GroupID uuid.UUID `gorm:"type:uuid;not null;index" json:"group_id"`

	Job   Job           `gorm:"foreignKey:JobID;constraint:OnDelete:CASCADE"   json:"-"`
	Group VariableGroup `gorm:"foreignKey:GroupID;constraint:OnDelete:CASCADE" json:"-"`
}

func (JobVariableGroup) TableName() string { return "job_variable_groups" }

type Node struct {
	Base
	OrganizationID uuid.UUID  `gorm:"type:uuid;not null;index"                    json:"organization_id"`
	Name           string     `gorm:"not null"                                    json:"name"`         // the machine's hostname, also its name in the cluster: never renamed
	DisplayName    string     `gorm:"not null;default:''"                         json:"display_name"` // the name given in the console, which MagicDNS follows; empty until given (see Label)
	TailscaleIP    string     `gorm:"not null"                                    json:"tailscale_ip"`
	HeadscaleID    string     `gorm:"default:''"                                  json:"headscale_id"` // Headscale peer ID — stable across IP changes
	Status         NodeStatus `gorm:"type:varchar(10);not null;default:'offline'" json:"status"`
	LastSeenAt     *time.Time `json:"last_seen_at"`

	// RemovalRequestedAt is set while a removal waits for Headscale to drop the
	// node's peer; the node is deleted once it has (see NodeService.Remove).
	RemovalRequestedAt *time.Time `gorm:"index"              json:"removal_requested_at,omitempty"`
	RemovalError       string     `gorm:"not null;default:''" json:"removal_error,omitempty"`

	// K3s
	K3sRole    K3sRole    `gorm:"type:varchar(10);not null;default:'agent'"    json:"k3s_role"`
	K3sVersion string     `json:"k3s_version"` // e.g. "v1.28.4+k3s1"
	K3sLabels  JSONObject `gorm:"type:jsonb;default:'{}'"                      json:"k3s_labels"`
	// e.g. {"meshploy.com/role": "builder", "topology.kubernetes.io/region": "us-east"}
	MeshRole MeshRole `gorm:"type:varchar(20);not null;default:''" json:"mesh_role"`
	// workload_builder | workload | builder - controls k8s labels/taints applied to this node

	// OS is what the machine runs, reported by the join script. Empty is Linux:
	// install.sh, the only other way in, runs on Linux alone.
	OS NodeOS `gorm:"type:varchar(10);not null;default:'linux'" json:"os"`

	// Public IP - set on gateway (server) nodes only; used for DNS instructions.
	PublicIP string `gorm:"not null;default:''" json:"public_ip"`

	// ControlURL is the Headscale address this machine's Tailscale client was
	// told to use when it joined, https://headscale.<primary at the time>. It
	// decides whether a domain can be removed: take away the name a node's
	// control connection goes to, and that node drops off the mesh. Empty on
	// the gateway, which reaches Headscale over loopback; empty on another
	// node means it joined through the install domain.
	ControlURL string `gorm:"not null;default:''" json:"control_url,omitempty"`

	// Capacity - populated by node agent heartbeat
	CPUCores float32 `json:"cpu_cores"`
	MemoryGB float32 `json:"memory_gb"`
	DiskGB   float32 `json:"disk_gb"`

	// NodeSecretHash holds the SHA-256 hex of the per-node secret issued at
	// provisioning-token registration. Empty for nodes registered via legacy mreg token.
	NodeSecretHash string `gorm:"not null;default:''" json:"-"`

	// OwnerID is the person this machine acts as on the mesh: whoever minted
	// the provisioning token it joined with, or whom an admin gave it to. A
	// member's machine reaches what that member may use; nil is a machine of
	// the organisation's, which reaches only what every node needs. Cleared
	// when the person is deleted or leaves the organisation.
	OwnerID *uuid.UUID `gorm:"type:uuid;index" json:"owner_id,omitempty"`

	// NeedsReview is a machine that joined by itself (with a registration or
	// provisioning token) and that no admin has looked at since: the console
	// marks it New and the overview asks an admin to check it was expected.
	NeedsReview bool `gorm:"not null;default:false" json:"needs_review"`

	// ProjectID is the project a member's computer was joined to, with a token
	// minted for it: a project's limits count its computers, and what the
	// computer shares belongs there. Nil is a machine of the organisation's.
	// Cleared when the project is deleted.
	ProjectID *uuid.UUID `gorm:"type:uuid;index" json:"project_id,omitempty"`

	// The cluster agent on this node, when it holds the cluster's server for
	// an API that reaches its cluster only through that agent: the
	// certificate the API pins, the token it presents, and the port it listens
	// on at the node's mesh address. Set once, at registration; at most one
	// node carries an agent (idx_one_cluster_agent).
	ClusterAgentCert  string          `gorm:"type:text;not null;default:''" json:"-"`
	ClusterAgentToken EncryptedString `gorm:"type:text"                     json:"-"`
	ClusterAgentPort  int             `gorm:"not null;default:0"            json:"-"`

	Organization Organization `gorm:"foreignKey:OrganizationID" json:"-"`
	Owner        *User        `gorm:"foreignKey:OwnerID;constraint:OnDelete:SET NULL" json:"-"`
}

// HasClusterAgent is whether the node carries a cluster agent's identity.
func (n *Node) HasClusterAgent() bool { return n.ClusterAgentCert != "" }

// Label is what to call the node in something a person reads.
func (n *Node) Label() string {
	if n.DisplayName != "" {
		return n.DisplayName
	}
	return n.Name
}

// ---------------------------------------------------------------------------
// Workloads  (unified polymorphic table)
// ---------------------------------------------------------------------------

type Service struct {
	Base
	ProjectID uuid.UUID   `gorm:"type:uuid;not null;index"                     json:"project_id"`
	StackID   *uuid.UUID  `gorm:"type:uuid;index"                              json:"stack_id"` // nullable — service may belong to a stack
	NodeID    *uuid.UUID  `gorm:"type:uuid;index"                              json:"node_id"`  // nullable = let K3s schedule
	Name      string      `gorm:"not null"                                     json:"name"`
	Type      ServiceType `gorm:"type:varchar(15);not null;default:'application'" json:"type"`

	// Slug is the Kubernetes object name, fixed when the service is created, so
	// renaming a service never renames its objects. It carries a random suffix
	// when the plain name is taken in the project, so the same template can be
	// deployed twice into it. Empty falls back to the name.
	Slug string `gorm:"index" json:"slug,omitempty"`

	// Runtime image.
	// - application/image builder: set at creation.
	// - application/other builders: populated after first successful build.
	// - database: set at creation (e.g. "postgres:15").
	Image string `json:"image"`

	// PullRegistryIntegrationID is set when the service's runtime image lives in a
	// private registry and no build is involved (pre-built / external image).
	// At deploy time this registry integration is used to create a K8s imagePullSecret.
	// nil = public image (no pull credentials needed).
	PullRegistryIntegrationID *uuid.UUID `gorm:"type:uuid" json:"pull_registry_integration_id,omitempty"`

	Status ServiceStatus `gorm:"type:varchar(10);not null;default:'stopped'" json:"status"`
	// DeployedAt is when this service last finished deploying. Nil means it
	// never has, which is what tells a stopped service that has run apart from
	// one that was only ever created: only the first can be started.
	DeployedAt *time.Time `json:"deployed_at"`
	Replicas   int        `gorm:"not null;default:1"                          json:"replicas"`

	// K8s resource spec (standard K8s quantity strings)
	CPURequest    string `gorm:"not null;default:'100m'"  json:"cpu_request"`
	CPULimit      string `gorm:"not null;default:'500m'"  json:"cpu_limit"`
	MemoryRequest string `gorm:"not null;default:'128Mi'" json:"memory_request"`
	MemoryLimit   string `gorm:"not null;default:'512Mi'" json:"memory_limit"`

	// Service-level env vars (AES-256-GCM encrypted .env block).
	// Merged with project-level env vars at deploy time; service keys win on conflict.
	EnvVars EncryptedString `gorm:"type:text" json:"-"`

	// Healthcheck probe - JSON-encoded []string command, zero int fields mean "use K8s default".
	HealthcheckCmd             string `gorm:"type:text;default:''"  json:"healthcheck_cmd,omitempty"`
	HealthcheckIntervalSecs    int32  `gorm:"default:0"             json:"healthcheck_interval_secs,omitempty"`
	HealthcheckTimeoutSecs     int32  `gorm:"default:0"             json:"healthcheck_timeout_secs,omitempty"`
	HealthcheckRetries         int32  `gorm:"default:0"             json:"healthcheck_retries,omitempty"`
	HealthcheckStartPeriodSecs int32  `gorm:"default:0"             json:"healthcheck_start_period_secs,omitempty"`

	// ReadyPath is asked over HTTP before an app gets requests, on ReadyPort
	// (0: the primary port). ReadyStartSecs is how long it may take to answer
	// the first time (0: a minute); until then it is neither sent requests nor
	// restarted. LivePath, asked once it has answered, restarts an app that
	// stops answering it; empty restarts nothing.
	ReadyPath      string `gorm:"not null;default:''" json:"ready_path,omitempty"`
	ReadyPort      int    `gorm:"not null;default:0"  json:"ready_port,omitempty"`
	ReadyStartSecs int32  `gorm:"not null;default:0"  json:"ready_start_secs,omitempty"`
	LivePath       string `gorm:"not null;default:''" json:"live_path,omitempty"`

	// MaxConcurrent is how many requests through its routes an app takes at
	// once (0: any number), all its replicas together. MaxWaiting more wait
	// for a place, up to MaxWaitSecs, and the proxy turns the rest away.
	MaxConcurrent int `gorm:"not null;default:0" json:"max_concurrent,omitempty"`
	MaxWaiting    int `gorm:"not null;default:0" json:"max_waiting,omitempty"`
	MaxWaitSecs   int `gorm:"not null;default:0" json:"max_wait_secs,omitempty"`
	// Restricted runs its container without root, without privileges and with a
	// read-only disk. It is set for an image known to work that way.
	Restricted bool `gorm:"not null;default:false" json:"-"`

	// Command and Args replace the image's ENTRYPOINT and CMD, as compose's
	// entrypoint: and command: do; empty keeps the image's own. They reach the
	// container as written.
	Command StringArray `gorm:"type:jsonb;not null;default:'[]'" json:"command,omitempty"`
	Args    StringArray `gorm:"type:jsonb;not null;default:'[]'" json:"args,omitempty"`
	// DNSAliases are further names the service answers to inside the cluster,
	// for a stack: compose's container_name and network aliases, which other
	// services in the same file reach it by. Each is a headless Service
	// pointing at the same pods.
	DNSAliases StringArray `gorm:"type:jsonb;not null;default:'[]'" json:"dns_aliases,omitempty"`
	// RunOnce marks a service that does its work and exits - a migration, a
	// setup step - rather than one kept up: it runs as a Kubernetes Job on
	// each deploy, and a successful run leaves it "completed". RunRetries is
	// how often a failed run is tried again.
	RunOnce bool `gorm:"not null;default:false" json:"run_once,omitempty"`
	// LatestDeployFailed is set when a deployment of this service fails and
	// cleared when one succeeds. A failed build leaves the service running
	// what it ran before, so "running" alone did not say that what runs is
	// not the latest.
	LatestDeployFailed bool `gorm:"not null;default:false" json:"latest_deploy_failed"`
	// LastLogs is the end of what the service wrote before it was last
	// stopped, kept because stopping deletes its pod and the pod's logs with
	// it. The Logs tab shows it while no pod runs.
	LastLogs   string     `gorm:"type:text;not null;default:''" json:"-"`
	LastLogsAt *time.Time `json:"-"`
	RunRetries int32      `gorm:"not null;default:0" json:"run_retries,omitempty"`
	// StartCommand is the console's start command: one line, run through the
	// image's /bin/sh, so pipes and && work. Set, it replaces Command and Args
	// and the image's own ENTRYPOINT and CMD; empty keeps them.
	StartCommand string `gorm:"not null;default:''" json:"start_command,omitempty"`

	// DismissedHints are the build hints someone set aside for this service,
	// comma-separated kinds: dismissing one hides it for everyone, since the
	// advice is about the service, not about who reads it.
	DismissedHints string `gorm:"not null;default:''" json:"dismissed_hints,omitempty"`

	// DeployedSpecHash fingerprints what last reached the cluster, so an apply
	// can tell a service that is behind from one that is current. The record
	// alone cannot: a rollout that is skipped, because a deploy was already in
	// flight, leaves the record correct and the cluster old, and every later
	// apply then sees nothing to do. Empty means nothing is recorded yet.
	DeployedSpecHash string `gorm:"not null;default:''" json:"-"`

	// LineageID ties the copies of one service across a project's environment
	// levels: web in staging and web in production are separate rows, one per
	// namespace, and promotion moves an image between them. Nil on a service
	// that has not been copied from another, which is its own lineage, so the
	// lineage of any service is COALESCE(lineage_id, id).
	LineageID *uuid.UUID `gorm:"type:uuid;index" json:"lineage_id,omitempty"`

	Project                 Project              `gorm:"foreignKey:ProjectID"                                         json:"-"`
	Node                    *Node                `gorm:"foreignKey:NodeID;constraint:OnDelete:SET NULL"               json:"-"`
	PullRegistryIntegration *RegistryIntegration `gorm:"foreignKey:PullRegistryIntegrationID;constraint:OnDelete:SET NULL" json:"-"`
	BuildConfig             *BuildConfig         `gorm:"foreignKey:ServiceID;constraint:OnDelete:CASCADE"             json:"-"`
	DatabaseConfig          *DatabaseConfig      `gorm:"foreignKey:ServiceID;constraint:OnDelete:CASCADE"             json:"-"`
	Deployments             []Deployment         `gorm:"foreignKey:ServiceID;constraint:OnDelete:CASCADE"             json:"-"`
	Ports                   []ServicePort        `gorm:"foreignKey:ServiceID;constraint:OnDelete:CASCADE"             json:"ports,omitempty"`
}

// ServicePort represents one exposed port on a service.
// Every port gets a ClusterIP entry (all pods can reach it);
// only is_public ports get a K8s NodePort (for proxy/external access).
//
// IsHTTP and IsPublic carry no gorm default on purpose. GORM leaves a field
// with a default out of the INSERT when its value is Go's zero, so with
// `default:true` an explicit false was stored as true: every database port,
// and any port a caller asked to keep internal, became HTTP and public.
type ServicePort struct {
	Base
	ServiceID uuid.UUID `gorm:"type:uuid;not null;index" json:"service_id"`
	Name      string    `gorm:"not null"                 json:"name"`       // e.g. "http", "grpc", "metrics"
	Port      int       `gorm:"not null"                 json:"port"`       // container port
	IsHTTP    bool      `gorm:"not null"                 json:"is_http"`    // speaks HTTP/1.1, routable via proxy
	IsPrimary bool      `gorm:"not null;default:false"   json:"is_primary"` // health check target; exactly one per service
	IsPublic  bool      `gorm:"not null"                 json:"is_public"`  // gets a K8s NodePort
	NodePort  int       `gorm:"default:0"                json:"node_port"`  // assigned NodePort; 0 = not yet deployed
	// PublishAddress and PublishPort are where a compose file published this
	// port on one particular address of its host - "100.81.6.12:5433:5432" -
	// which a deploy turns into a TCP route bound to that address alone.
	// Empty for a port published everywhere or nowhere.
	PublishAddress string `gorm:"not null;default:''" json:"publish_address,omitempty"`
	PublishPort    int    `gorm:"not null;default:0"  json:"publish_port,omitempty"`
}

func (ServicePort) TableName() string { return "service_ports" }

// BuildConfig holds app-specific build settings. 1:1 with Service (type=application).
type BuildConfig struct {
	Base
	ServiceID uuid.UUID   `gorm:"type:uuid;not null;uniqueIndex" json:"service_id"`
	Builder   BuilderType `gorm:"type:varchar(15);not null"      json:"builder"`

	// Git source
	GitIntegrationID *uuid.UUID `gorm:"type:uuid"              json:"git_integration_id"`
	GitRepo          string     `json:"git_repo"`
	Branch           string     `gorm:"default:'main'"         json:"branch"`
	RootDir          string     `gorm:"default:'.'"            json:"root_dir"` // the app's folder within the repository; "." is its root
	// Uploaded source: a folder sent as a tar.gz instead of a repository,
	// kept as a blob in the registry the service's images go to, in a
	// repository of its own (UploadRepo). Built when GitRepo is empty; a Git
	// source wins when both are set. Only the latest upload is kept: a
	// rollback goes back to an image, never to a source.
	UploadRepo   string     `gorm:"not null;default:''" json:"-"`
	UploadDigest string     `gorm:"not null;default:''" json:"upload_digest,omitempty"` // sha256:<hex> of the tar.gz
	UploadName   string     `gorm:"not null;default:''" json:"upload_name,omitempty"`   // the folder's name
	UploadSize   int64      `gorm:"not null;default:0"  json:"upload_size,omitempty"`   // bytes, packed
	UploadFiles  int        `gorm:"not null;default:0"  json:"upload_files,omitempty"`
	UploadedAt   *time.Time `json:"uploaded_at,omitempty"`
	// Dockerfile builder
	DockerfilePath string `gorm:"default:'Dockerfile'" json:"dockerfile_path"`
	// InstallCommand and BuildCommand replace what Railpack would
	// work out for itself; empty leaves it to Railpack. A Dockerfile build
	// ignores both: its steps are in the Dockerfile.
	InstallCommand string     `gorm:"not null;default:''" json:"install_command,omitempty"`
	BuildCommand   string     `gorm:"not null;default:''" json:"build_command,omitempty"`
	BuildArgs      EnvVarsMap `gorm:"type:jsonb;default:'{}'" json:"build_args"`

	// Build-time environment variables - KEY=VALUE, one per line.
	// Passed to railpack (export) or dockerfile (--build-arg).
	// Encrypted at rest; accessed via GET .../build-config/env-vars.
	BuildEnvVars EncryptedString `gorm:"type:text" json:"-"`

	// BuilderNode pins builds to a specific K8s node (k8s_node_name).
	// Empty string = any node with meshploy.com/role=builder (default).
	BuilderNode string `gorm:"not null;default:''" json:"builder_node"`

	// Resource requests for the build job pod.
	// Empty = use service layer defaults (250m CPU, 1Gi memory).
	BuilderCPURequest    string `gorm:"not null;default:''" json:"builder_cpu_request"`
	BuilderMemoryRequest string `gorm:"not null;default:''" json:"builder_memory_request"`

	// Resource limits for the build job pod. An empty memory limit is 4Gi, or
	// the request when that is larger; an empty CPU limit leaves builds free to
	// use spare CPU. Memory is what must be bounded: a build without a cap can
	// take the node's memory, and on the gateway the control plane with it.
	BuilderCPULimit    string `gorm:"not null;default:''" json:"builder_cpu_limit"`
	BuilderMemoryLimit string `gorm:"not null;default:''" json:"builder_memory_limit"`

	// Registry to push the built image to.
	// nil = use the internal mesh registry (default, zero-config CE experience).
	RegistryIntegrationID *uuid.UUID `gorm:"type:uuid" json:"registry_integration_id"`

	// Populated after a successful build - used for the next deployment.
	LastBuiltImage string     `json:"last_built_image"`
	LastBuiltAt    *time.Time `json:"last_built_at"`

	// Images kept for rollback. Any deployment whose image is still in the
	// registry can be rolled back to; this says how many are kept. On, the
	// images of all but the last ImageRetention successful deployments are
	// removed after each build; off, every image is kept. A service made on
	// its own starts on, keeping 3; a stack's services take the stack's
	// setting, which starts off. The column keeps its old name.
	RollbackEnabled bool `gorm:"not null;default:false" json:"rollback_enabled"`
	ImageRetention  int  `gorm:"not null;default:3"     json:"image_retention"`
	// ImagesKept is how many images the service's deployments still have in
	// the registry: what it can roll back to. Read, not stored.
	ImagesKept int `gorm:"-" json:"images_kept"`
	// RepoURL is the repository's page on its provider, for a build from a
	// repository. Read, not stored.
	RepoURL string `gorm:"-" json:"repo_url,omitempty"`

	// Auto-deploy - when enabled, a push to the tracked branch triggers a new build.
	// Works via GitHub App webhook (for private repos) or a per-service deploy token.
	AutoDeploy bool `gorm:"not null;default:false" json:"auto_deploy"`
	// WatchPaths narrows deploy-on-push to the parts of a repository this
	// service is built from: a push that touches none of them is ignored.
	// Empty means every push builds, which is what it did before.
	WatchPaths StringArray `gorm:"type:jsonb;not null;default:'[]'" json:"watch_paths"`
	// WorkspaceBuild builds an app of a JavaScript workspace from the
	// repository's root, where the install links the workspace's own packages
	// it imports; RootDir stays the app's folder, which its build and start
	// commands name.
	WorkspaceBuild bool            `gorm:"not null;default:false" json:"workspace_build"`
	DeployToken    EncryptedString `gorm:"type:text"              json:"deploy_token"`
	// DeployHookHost is the host the deploy webhook was last called through,
	// and DeployHookCalledAt when. The webhook URL is pasted into someone's CI,
	// which Meshploy cannot see or change - so the only way to know a CI job
	// still calls a domain being removed is to watch where the calls arrive.
	// Written only for a call carrying a valid token.
	DeployHookHost     string     `gorm:"not null;default:''" json:"deploy_hook_host,omitempty"`
	DeployHookCalledAt *time.Time `json:"deploy_hook_called_at,omitempty"`

	Service             Service              `gorm:"foreignKey:ServiceID"                                        json:"-"`
	GitIntegration      *GitIntegration      `gorm:"foreignKey:GitIntegrationID;constraint:OnDelete:SET NULL"    json:"-"`
	RegistryIntegration *RegistryIntegration `gorm:"foreignKey:RegistryIntegrationID;constraint:OnDelete:SET NULL" json:"-"`
}

// BuildContext is the folder a build runs in: the app's, or the
// repository's root for an app built as its workspace's.
func (bc BuildConfig) BuildContext() string {
	if bc.WorkspaceBuild {
		return "."
	}
	return bc.RootDir
}

// BuildsFromUpload says a build takes the uploaded folder: there is one, and
// no repository, which would win.
func (bc BuildConfig) BuildsFromUpload() bool {
	return bc.GitRepo == "" && bc.UploadDigest != ""
}

// DatabaseConfig holds managed-database settings. 1:1 with Service (type=database).
type DatabaseConfig struct {
	Base
	ServiceID uuid.UUID      `gorm:"type:uuid;not null;uniqueIndex" json:"service_id"`
	Engine    DatabaseEngine `gorm:"type:varchar(10);not null"      json:"engine"`
	Version   string         `gorm:"not null"                       json:"version"` // e.g. "15", "8.0", "7"
	StorageGB int            `gorm:"not null;default:10"            json:"storage_gb"`

	// K8s resource name: {slugify(name)}-{random6}. Stable after creation.
	Slug string `gorm:"not null;default:''" json:"slug"`

	// User-supplied credentials (encrypted at rest, exposed in API for connection strings).
	DBName     string          `gorm:"not null;default:''" json:"db_name"`
	DBUser     string          `gorm:"not null;default:''" json:"db_user"`
	DBPassword EncryptedString `gorm:"type:text"           json:"db_password"`

	// MeshExposed publishes the database's port on every node, so it can be
	// reached over the mesh. Off by default: a database is in-cluster only
	// until someone asks for more.
	MeshExposed bool `gorm:"not null;default:false" json:"mesh_exposed"`

	// NodePort assigned by K8s for direct mesh access. 0 = not exposed.
	NodePort int `gorm:"default:0" json:"node_port"`

	// NodePortMeshOnly is computed (not stored): true when this cluster binds
	// NodePorts to the mesh range alone. False means an exposed port answers on
	// every interface of every node, which the console warns about.
	// Set by the service layer after loading from DB.
	NodePortMeshOnly bool `gorm:"-" json:"nodeport_mesh_only"`

	// PasswordHidden is computed (not stored): true when DBPassword was left
	// out because the caller may see the database but not change it. The
	// password is its superuser's, so it is a secret like any other.
	PasswordHidden bool `gorm:"-" json:"password_hidden,omitempty"`

	Service Service `gorm:"foreignKey:ServiceID" json:"-"`
}

// Stack is a Docker Compose-style group of services defined by a single YAML spec.
// Services that belong to a stack have their StackID set to this row's ID.
type StackGitMode string

const (
	StackGitModeRaw  StackGitMode = ""     // inline spec, no git
	StackGitModeFile StackGitMode = "file" // fetch compose file only
	StackGitModeRepo StackGitMode = "repo" // clone whole repo
)

// StackRun is one Sync or Apply of a stack, and how its rollout went: the
// services it rolled out in the order compose starts them, each with its
// deployment, and what the apply said. Kept so a rollout that goes on after
// the request - later depends_on layers wait for earlier ones - can be
// followed, and looked back on.
type StackRun struct {
	Base
	StackID     uuid.UUID  `gorm:"type:uuid;not null;index" json:"stack_id"`
	Kind        string     `gorm:"type:varchar(10);not null" json:"kind"` // sync, apply
	TriggeredBy *uuid.UUID `gorm:"type:uuid" json:"triggered_by,omitempty"`
	// Commit is what a Sync fetched; empty for an Apply.
	Commit string `gorm:"not null;default:''" json:"commit,omitempty"`
	// Status is running until the last layer has finished, then succeeded,
	// failed (a service in it failed), or stopped (a layer failed, so what
	// depends on it was not started).
	Status string `gorm:"type:varchar(12);not null;default:'running'" json:"status"`
	// Result is the apply's lists as JSON: created, updated, deleted,
	// errors, warnings.
	Result string `gorm:"type:text;not null;default:''" json:"-"`
	// Rollout is the services it rolls out as JSON, each with its layer,
	// deployment and state.
	Rollout    string     `gorm:"type:text;not null;default:''" json:"-"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

// Stack run states.
const (
	StackRunRunning   = "running"
	StackRunSucceeded = "succeeded"
	StackRunFailed    = "failed"
	StackRunStopped   = "stopped"
)

type Stack struct {
	Base
	ProjectID     uuid.UUID   `gorm:"type:uuid;not null;index"                      json:"project_id"`
	Name          string      `gorm:"not null"                                      json:"name"`
	Spec          string      `gorm:"type:text;not null;default:''"                 json:"spec"`
	Variables     JSONObject  `gorm:"type:jsonb;not null;default:'{}'"              json:"variables"`
	Status        StackStatus `gorm:"type:varchar(10);not null;default:'idle'"      json:"status"`
	LastAppliedAt *time.Time  `json:"last_applied_at"`

	// Git source fields - non-empty GitMode means the spec is managed from git.
	GitMode          StackGitMode `gorm:"type:varchar(10);not null;default:''" json:"git_mode"`
	GitRepo          string       `gorm:"not null;default:''"                  json:"git_repo"`
	GitBranch        string       `gorm:"not null;default:'main'"              json:"git_branch"`
	GitPath          string       `gorm:"not null;default:'docker-compose.yml'" json:"git_path"`
	GitIntegrationID *uuid.UUID   `gorm:"type:uuid"                            json:"git_integration_id"`
	GitLastSyncedAt  *time.Time   `json:"git_last_synced_at"`
	GitLastSyncSHA   string       `gorm:"not null;default:''"                  json:"git_last_sync_sha"`

	// Template provenance - non-empty TemplateID means this stack was created from
	// a template (a third stack source, alongside inline and git). Mirrors the
	// git-source fields; the hook for "template update available" detection.
	TemplateID      string `gorm:"not null;default:''" json:"template_id"`
	TemplateVersion string `gorm:"not null;default:''" json:"template_version"`

	// Images kept for rollback by the stack's built services, as a service's
	// own setting says (BuildConfig.RollbackEnabled): off keeps every image.
	// A service's own x-meshploy rollback in the compose file wins over it.
	RollbackEnabled bool `gorm:"not null;default:false" json:"rollback_enabled"`
	ImageRetention  int  `gorm:"not null;default:3"     json:"image_retention"`

	// MaxParallelBuilds is how many of the stack's services a rollout builds
	// at once; 0 is no cap. A layer of many services built from source all
	// building together can take a small server's CPU and memory at once;
	// capped, the rest wait their turn, and a service that only runs an image
	// never waits.
	MaxParallelBuilds int `gorm:"not null;default:0" json:"max_parallel_builds"`

	Project        Project         `gorm:"foreignKey:ProjectID"                            json:"-"`
	Services       []Service       `gorm:"foreignKey:StackID;constraint:OnDelete:SET NULL" json:"-"`
	Volumes        []Volume        `gorm:"foreignKey:StackID;constraint:OnDelete:SET NULL" json:"-"`
	Routes         []Route         `gorm:"foreignKey:StackID;constraint:OnDelete:SET NULL" json:"-"`
	GitIntegration *GitIntegration `gorm:"foreignKey:GitIntegrationID;constraint:OnDelete:SET NULL" json:"-"`
}

func (Stack) TableName() string { return "stacks" }

// ---------------------------------------------------------------------------
// Volumes - project-scoped persistent storage (backed by K8s PVCs)
// ---------------------------------------------------------------------------

type VolumeStatus string

const (
	// VolumeIdle means no storage has been provisioned yet because nothing has
	// mounted the volume. With a WaitForFirstConsumer provisioner (k3s ships
	// local-path) that is the normal resting state, not a failure in progress -
	// which is why it is not called "pending".
	VolumeIdle VolumeStatus = "idle"
	// VolumeReady means the claim is bound and the storage is usable.
	VolumeReady VolumeStatus = "ready"
	// VolumeFailed means the claim should exist but does not, or is bound to a
	// node that has left the cluster. Neither resolves on its own.
	VolumeFailed VolumeStatus = "failed"
)

type Volume struct {
	Base
	ProjectID uuid.UUID    `gorm:"type:uuid;not null;index"           json:"project_id"`
	Name      string       `gorm:"not null"                           json:"name"`
	Slug      string       `gorm:"not null;uniqueIndex"               json:"slug"` // K8s PVC name
	StorageGB int          `gorm:"not null;default:5"                 json:"storage_gb"`
	Status    VolumeStatus `gorm:"type:varchar(15);default:'idle'" json:"status"`
	// NodeID pins where the volume is provisioned. nil = auto-schedule: the
	// provisioner picks when the first pod mounts it (local-path uses
	// WaitForFirstConsumer). Once the PVC is bound the choice is immutable -
	// local-path storage is node-local and cannot be moved.
	NodeID *uuid.UUID `gorm:"type:uuid;index" json:"node_id"`
	// StackID records the stack whose apply created this volume, so the UI can
	// show where a resource came from. SET NULL on stack delete, like Service:
	// losing the stack must not destroy stored data.
	StackID *uuid.UUID `gorm:"type:uuid;index" json:"stack_id"`

	Project Project       `gorm:"foreignKey:ProjectID"                            json:"-"`
	Node    *Node         `gorm:"foreignKey:NodeID;constraint:OnDelete:SET NULL"  json:"-"`
	Mounts  []VolumeMount `gorm:"foreignKey:VolumeID;constraint:OnDelete:CASCADE" json:"mounts,omitempty"`
}

func (Volume) TableName() string { return "volumes" }

// VolumeMount represents a volume attached to a service at a given mount path.
// A volume can only be attached to one service at a time (enforced in the service layer).
type VolumeMount struct {
	Base
	VolumeID  uuid.UUID `gorm:"type:uuid;not null;index"  json:"volume_id"`
	ServiceID uuid.UUID `gorm:"type:uuid;not null;index"  json:"service_id"`
	MountPath string    `gorm:"not null"                   json:"mount_path"`

	Volume  Volume  `gorm:"foreignKey:VolumeID"                                     json:"volume,omitempty"`
	Service Service `gorm:"foreignKey:ServiceID;constraint:OnDelete:CASCADE"        json:"-"`
}

func (VolumeMount) TableName() string { return "volume_mounts" }

// NodeRegistrationToken is a long-lived pre-shared token that allows a worker
// node to self-register into the org's node list without a user JWT.
// There is at most one token per organisation (unique index on OrganizationID).
// Regenerating replaces the existing row via upsert.
type NodeRegistrationToken struct {
	Base
	OrganizationID uuid.UUID `gorm:"type:uuid;not null;uniqueIndex" json:"organization_id"`
	Token          string    `gorm:"not null"                       json:"token"`

	Organization Organization `gorm:"foreignKey:OrganizationID" json:"-"`
}

func (NodeRegistrationToken) TableName() string { return "node_registration_tokens" }

// NodeProvisioningToken is a single-use token that allows exactly one worker
// node to self-register. Generated by an admin before shipping a node; the
// plaintext token is shown once (only the SHA-256 hash is stored). On first use
// the node secret is issued and UsedAt is stamped - any further attempt with the
// same token is rejected.
type NodeProvisioningToken struct {
	Base
	OrganizationID uuid.UUID  `gorm:"type:uuid;not null;index" json:"organization_id"`
	TokenHash      string     `gorm:"not null;uniqueIndex"     json:"-"`
	Label          string     `gorm:"not null"                 json:"label"`
	UsedAt         *time.Time `                                json:"used_at"`
	ExpiresAt      *time.Time `                                json:"expires_at"`
	// MeshRole is what the node becomes, decided when the token is minted
	// rather than asked of the machine. Empty means the default.
	MeshRole MeshRole `gorm:"type:varchar(20);not null;default:''" json:"mesh_role,omitempty"`
	// ProvisionedAt records the pre-mesh call that handed out a Headscale
	// pre-auth key for this token. UsedAt still marks registration, which
	// happens afterwards from inside the mesh; this stops one token from
	// minting mesh credentials over and over.
	ProvisionedAt *time.Time `json:"provisioned_at,omitempty"`
	// ClusterAgent marks a token that registers the node holding the cluster's
	// server, with its cluster agent, for an API that reaches its cluster only
	// through one. Such a token registers nothing else, and no other token
	// registers an agent.
	ClusterAgent bool `gorm:"not null;default:false" json:"cluster_agent,omitempty"`
	// CreatedBy is who minted the token; the machine that joins with it is
	// theirs (Node.OwnerID). Nil for a token minted before owners existed.
	CreatedBy *uuid.UUID `gorm:"type:uuid" json:"created_by,omitempty"`
	// ProjectID is the project a member minted the token for, to join their
	// own computer to it: the machine joins the network only, is theirs, and
	// belongs to that project (Node.ProjectID). Always the project itself,
	// never one of its levels. Nil for a token an admin minted for the
	// organisation.
	ProjectID *uuid.UUID `gorm:"type:uuid;index" json:"project_id,omitempty"`
	// Phone marks an admin's leave for CreatedBy to add one phone, by signing
	// in on it. Its plaintext is never shown.
	Phone bool `gorm:"not null;default:false" json:"phone,omitempty"`

	Organization Organization `gorm:"foreignKey:OrganizationID" json:"-"`
}

func (NodeProvisioningToken) TableName() string { return "node_provisioning_tokens" }

// ---------------------------------------------------------------------------
// Domains
// ---------------------------------------------------------------------------

// DNSMode is how a base domain's DNS is arranged, which decides what an
// internal route's certificate can be. It is per domain, not per server: two
// base domains on one gateway can differ.
type DNSMode string

const (
	// DNSModeDelegation - the zone is delegated here by NS, so CoreDNS is
	// authoritative for it and Caddy can answer DNS-01 by writing into the
	// challenge zone. Internal names get a real wildcard certificate.
	DNSModeDelegation DNSMode = "delegation"
	// DNSModeOnDemand - DNS stays with the operator's provider. Public names are
	// issued per hostname over HTTP-01; internal names have no way to be
	// validated by a public CA and are signed by Caddy's own authority.
	DNSModeOnDemand DNSMode = "ondemand"
	// DNSModeLocal - no public DNS at all: an install on a local network,
	// reached by its LAN address and .local name. Every name is signed by
	// Caddy's own authority and answered only on the mesh. Set by the
	// installer; a domain is never switched into or out of it.
	DNSModeLocal DNSMode = "local"
)

// Domain represents an org-owned base domain managed by the org's CoreDNS + Caddy.
// CE limit: 1 domain per org (enforced in service layer). EE removes this limit.
//
// base_domain is immutable once set - users must add a new domain and delete the old one.
// internal_subdomain and preview_subdomain are mutable (wildcard TLS makes renames cheap).
type Domain struct {
	Base
	OrganizationID uuid.UUID `gorm:"type:uuid;not null;index"         json:"organization_id"`
	// Global unique index prevents cross-org domain hijacking (combined with
	// ownership verification via DNS TXT record).
	BaseDomain        string `gorm:"uniqueIndex;not null"             json:"base_domain"`
	InternalSubdomain string `gorm:"not null;default:'internal'"      json:"internal_subdomain"`
	PreviewSubdomain  string `gorm:"not null;default:'preview'"       json:"preview_subdomain"`
	// Pending domains cannot be used for routing until verified.
	Verified bool `gorm:"default:false" json:"verified"`
	// DNS TXT record value for ownership proof:
	//   _meshploy-verify.{base_domain}  TXT  {verify_token}
	//
	// Returned to the console because it is meant to be published: it goes into
	// the operator's public DNS, where anyone can read it. Knowing it proves
	// nothing - only publishing it under this domain does - so hiding it would
	// only stop the console showing the record the operator has to add.
	VerifyToken string `gorm:"not null" json:"verify_token,omitempty"`

	// IsPrimary marks the one domain whose platform subdomains actually serve -
	// console, api, headscale - and which a new route defaults to. Every other
	// base domain is just as live for routing; primary is a pointer, not a tier.
	// A partial unique index keeps it to one per org.
	IsPrimary bool `gorm:"default:false"                    json:"is_primary"`
	// FormerPrimary marks a domain the primary moved away from. Its platform
	// names keep serving - the console someone is on, the headscale name
	// workers joined through - until it is retired and removed.
	FormerPrimary bool `gorm:"not null;default:false"           json:"former_primary"`
	// DNSMode has no default: a guessed delegation would render the edge for
	// an NS delegation nobody made, and certificates would stop renewing. Empty
	// is filled by the API from the install's DNS_MODE at start.
	DNSMode DNSMode `gorm:"not null;default:''"             json:"dns_mode"`
	// RetiringAt is when somebody began retiring this domain. Set, it disappears
	// from the base-domain picker so nothing new can attach to it, and the
	// console shows what is still holding it. Everything already on it keeps
	// serving; retiring stops new attachments, it does not switch anything off.
	// Null means no, as elsewhere in this schema, and clearing it undoes the
	// decision.
	RetiringAt *time.Time `json:"retiring_at,omitempty"`
	// DNSProviderID is the connected provider that writes this domain's
	// records and proves control of it for its certificates. Only an on-demand
	// domain has one; null means its records are written by hand.
	DNSProviderID *uuid.UUID `gorm:"type:uuid;index" json:"dns_provider_id,omitempty"`
	// ProjectID reserves the domain for one project and its environment
	// levels: only their routes may use it, and it is offered to no other.
	// Null, every project of the organization may. Where several tenants'
	// projects share an organization, each one's own address is theirs alone.
	ProjectID *uuid.UUID `gorm:"type:uuid;index" json:"project_id,omitempty"`

	Organization Organization `gorm:"foreignKey:OrganizationID"                        json:"-"`
	// RESTRICT: domain cannot be deleted while routes reference it.
	Routes []Route `gorm:"foreignKey:DomainID;constraint:OnDelete:RESTRICT" json:"-"`
}

// DNSProvider is a connected account at a DNS host, through which Meshploy
// writes an on-demand domain's records and proves control of it for wildcard
// certificates. The zone stays the operator's: only records carrying this
// installation's comment are ever changed.
type DNSProvider struct {
	Base
	OrganizationID uuid.UUID       `gorm:"type:uuid;not null;index"  json:"organization_id"`
	Name           string          `gorm:"not null"                  json:"name"`
	Kind           string          `gorm:"type:varchar(20);not null" json:"kind"`
	Token          EncryptedString `gorm:"type:text;not null" json:"-"`
	// Zones are the zones the token may write in, as of CheckedAt: what the
	// console shows and offers, refreshed by checking again.
	Zones     []string   `gorm:"serializer:json;type:text" json:"zones"`
	CheckedAt *time.Time `json:"checked_at,omitempty"`

	Organization Organization `gorm:"foreignKey:OrganizationID" json:"-"`
}

func (DNSProvider) TableName() string { return "dns_providers" }

// IgnoredEndpoint is a discovered endpoint somebody has decided about: known,
// correct as it is, leave it alone.
//
// Keyed on the node, address and port rather than on a container: the unit
// Discovery lists is a port, and the container behind it can be recreated with
// a new id without changing the decision. Org-scoped, because a discovered
// endpoint belongs to no project - only the route it might lead to does.
//
// Not surfaced in the console today. Discovery is a view of what a server runs,
// not a list to be cleared, so nothing there asks to dismiss a row. The table
// and its endpoints stay for the case that earns them: a "new endpoint appeared
// on this node" notification, which needs a baseline of known ones to compare
// against.
type IgnoredEndpoint struct {
	Base
	OrganizationID uuid.UUID `gorm:"type:uuid;not null;index"                            json:"organization_id"`
	NodeID         uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:idx_ignored_endpoint" json:"node_id"`
	Address        string    `gorm:"not null;uniqueIndex:idx_ignored_endpoint"           json:"address"`
	Port           int       `gorm:"not null;uniqueIndex:idx_ignored_endpoint"           json:"port"`
	// Note is why, in the operator's words.
	Note string `gorm:"not null;default:''" json:"note"`
	// IgnoredBy is who decided, so the reason has an author.
	IgnoredBy *uuid.UUID `gorm:"type:uuid" json:"ignored_by"`

	Organization Organization `gorm:"foreignKey:OrganizationID" json:"-"`
	Node         Node         `gorm:"foreignKey:NodeID;constraint:OnDelete:CASCADE" json:"-"`
}

// ---------------------------------------------------------------------------
// Traffic
// ---------------------------------------------------------------------------

type Route struct {
	Base
	OrganizationID uuid.UUID `gorm:"type:uuid;not null;index"  json:"organization_id"`
	ProjectID      uuid.UUID `gorm:"type:uuid;not null;index"  json:"project_id"`
	// DomainID links to the managed Domain. Nullable for manually-specified hostnames.
	DomainID  *uuid.UUID `gorm:"type:uuid;index"           json:"domain_id"`
	Zone      RouteZone  `gorm:"type:varchar(10)"           json:"zone"`     // public|internal|preview
	Subdomain string     `json:"subdomain"`                                  // prefix, e.g. "keeper"
	Hostname  string     `gorm:"uniqueIndex;not null"       json:"hostname"` // hot-path proxy lookup (denormalised)
	// Custom-domain verification. Only relevant when DomainID IS NULL.
	CustomDomainVerified    bool   `gorm:"default:false"       json:"custom_domain_verified"`
	CustomDomainVerifyToken string `gorm:"not null;default:''" json:"custom_domain_verify_token"`
	// StackID records the stack that created this route (a template deploy
	// exposes services through one). SET NULL on stack delete.
	StackID *uuid.UUID `gorm:"type:uuid;index" json:"stack_id"`
	// StackDeclared marks a route the stack's file declares (`x-meshploy.route`):
	// each apply makes it if it is missing and removes it once the file no
	// longer names it. A route with a StackID and no StackDeclared was made
	// some other way and is never touched by an apply.
	StackDeclared bool `gorm:"not null;default:false" json:"stack_declared"`

	// Published decides whether the route carries traffic. A paused route is
	// kept with its targets but answers as if it did not exist, and gets no
	// certificate, so it can be prepared before it goes live. Existing rows
	// became published when the column was added.
	Published bool `gorm:"not null;default:true" json:"published"`

	// AwaitingDeploy marks a route copied into an environment level with the
	// service it serves, before that service has run there: it is paused, its
	// address unknown, and it is published by the service's first successful
	// deploy. A route an operator paused by hand never carries it.
	AwaitingDeploy bool `gorm:"not null;default:false" json:"awaiting_deploy"`
	// PublishedChangedAt and PublishedChangedBy record the last publish or
	// pause. Nil on a route that was never changed.
	PublishedChangedAt *time.Time `json:"published_changed_at"`
	PublishedChangedBy *uuid.UUID `gorm:"type:uuid" json:"published_changed_by"`

	// ShareOwnerID marks a share: a route a member made to a port of a
	// machine of their own (`meshploy share`), in their personal project.
	// ShareExpiresAt is when it is stopped by itself, nil for one kept until
	// stopped; SharedFrom names whose machine it is, for the proxy's page
	// when that machine does not answer.
	ShareOwnerID   *uuid.UUID `gorm:"type:uuid;index" json:"share_owner_id,omitempty"`
	ShareExpiresAt *time.Time `json:"share_expires_at,omitempty"`
	SharedFrom     string     `gorm:"not null;default:''" json:"shared_from,omitempty"`

	Organization Organization  `gorm:"foreignKey:OrganizationID" json:"-"`
	Project      Project       `gorm:"foreignKey:ProjectID"      json:"-"`
	Domain       *Domain       `gorm:"foreignKey:DomainID"       json:"-"`
	Targets      []RouteTarget `gorm:"foreignKey:RouteID;constraint:OnDelete:CASCADE" json:"targets"`
}

// RouteTarget maps one path prefix on a Route to a backend service or node.
type RouteTarget struct {
	Base
	RouteID    uuid.UUID  `gorm:"type:uuid;not null;index"  json:"route_id"`
	Path       string     `gorm:"not null;default:'/'"      json:"path"`
	StripPath  bool       `gorm:"not null;default:false"    json:"strip_path"`
	ServiceID  *uuid.UUID `gorm:"type:uuid;index"           json:"service_id"`
	NodeID     *uuid.UUID `gorm:"type:uuid;index"           json:"node_id"`
	TargetIP   string     `gorm:"not null;default:''"       json:"target_ip"`
	TargetPort int        `gorm:"not null;default:0"        json:"target_port"`
	// ServicePort is the service's own port a service target routes to, as
	// the route named it; 0 follows the service's primary public port.
	// Recorded so resolving the target again - when a paused route is
	// published - reaches the same port and not whichever is primary.
	ServicePort int `gorm:"not null;default:0" json:"service_port"`
	// TargetTLS makes the hop to the target HTTPS instead of HTTP, for
	// something that only speaks TLS - another Caddy, a Home Assistant, an
	// appliance. The certificate is not verified: the target is named by
	// address, on this machine or across the mesh, so there is no name to
	// verify it against and the hop is already carried by WireGuard.
	TargetTLS       bool       `gorm:"not null;default:false" json:"target_tls"`
	RedirectRouteID *uuid.UUID `gorm:"type:uuid;index"           json:"redirect_route_id"`
	RedirectCode    int        `gorm:"not null;default:301"      json:"redirect_code"`

	Route         *Route   `gorm:"foreignKey:RouteID"         json:"-"`
	Service       *Service `gorm:"foreignKey:ServiceID"       json:"-"`
	Node          *Node    `gorm:"foreignKey:NodeID"          json:"-"`
	RedirectRoute *Route   `gorm:"foreignKey:RedirectRouteID" json:"-"`
}

// TCPRouteStatus is what the gateway managed to do with the route. A port it
// could not bind has to be visible: the listener lives in the proxy, so nothing
// the caller did returns the failure.
type TCPRouteStatus string

const (
	TCPRoutePending TCPRouteStatus = "pending" // saved, not yet picked up
	TCPRouteOpen    TCPRouteStatus = "open"    // listening on the gateway
	TCPRouteFailed  TCPRouteStatus = "failed"  // could not bind; LastError says why
	TCPRoutePaused  TCPRouteStatus = "paused"  // not published: the gateway holds no listener
)

// TCPRouteZone is where a forwarded port is reachable from.
type TCPRouteZone string

const (
	// TCPZonePublic binds every interface: the internet, subject to the host
	// firewall and the route's allowlist.
	TCPZonePublic TCPRouteZone = "public"
	// TCPZoneMesh binds the gateway's mesh address alone. Its use is a port
	// bound to loopback on the gateway, which nothing on the mesh can reach.
	TCPZoneMesh TCPRouteZone = "mesh"
	// TCPZoneLocal binds loopback alone: reachable through an SSH tunnel to the
	// gateway, and from nowhere else.
	TCPZoneLocal TCPRouteZone = "local"
	// TCPZoneAddress binds one address the gateway has, given in BindAddress:
	// what a compose file means by publishing on 100.81.6.12 rather than
	// everywhere.
	TCPZoneAddress TCPRouteZone = "address"
)

// TCPRoute publishes one non-HTTP port on the gateway and forwards it over the
// mesh to a service or a node.
//
// Separate from Route, which carries a hostname and paths: a raw TCP connection
// has neither, so the gateway port is the whole address and is unique across
// the gateway rather than per project. HTTP keeps its own path, where a
// hostname distinguishes routes sharing port 443.
type TCPRoute struct {
	Base
	OrganizationID uuid.UUID `gorm:"type:uuid;not null;index" json:"organization_id"`
	ProjectID      uuid.UUID `gorm:"type:uuid;not null;index" json:"project_id"`
	// GatewayPort is the port the gateway listens on, unique across it.
	GatewayPort int `gorm:"uniqueIndex;not null" json:"gateway_port"`

	// The target: a service's published port, or a port on a node (the TCP twin
	// of an HTTP route's "Node + port", for something running outside Meshploy).
	ServiceID *uuid.UUID `gorm:"type:uuid;index" json:"service_id"`
	// ServicePort is the container port chosen on that service, which the
	// address below was resolved from.
	ServicePort int        `gorm:"not null;default:0" json:"service_port"`
	NodeID      *uuid.UUID `gorm:"type:uuid;index"    json:"node_id"`

	// Where the gateway forwards to, resolved when the route is saved and
	// denormalised for the proxy's hot path, as a route target is.
	TargetIP   string `gorm:"not null;default:''" json:"target_ip"`
	TargetPort int    `gorm:"not null;default:0"  json:"target_port"`

	// Zone is where the gateway binds the port: every interface (public), the
	// mesh address alone, or loopback alone. It decides who can reach the port
	// at all, where AllowedCIDRs decides who may connect once they can.
	// Existing rows are public, which is what they have always been.
	Zone TCPRouteZone `gorm:"type:varchar(10);not null;default:'public'" json:"zone"`
	// BindAddress is the address an "address" route binds; empty otherwise.
	BindAddress string `gorm:"not null;default:''" json:"bind_address,omitempty"`
	// FromPublish marks a route made from a service port's PublishAddress: it
	// follows that port, and goes when the port stops asking for it.
	FromPublish bool `gorm:"not null;default:false" json:"from_publish,omitempty"`

	// AllowedCIDRs restricts who may connect. Empty means anyone who can reach
	// the port, which on the gateway is the internet.
	AllowedCIDRs StringArray `gorm:"type:jsonb;not null;default:'[]'" json:"allowed_cidrs"`

	Status    TCPRouteStatus `gorm:"type:varchar(10);not null;default:'pending'" json:"status"`
	LastError string         `gorm:"not null;default:''"                         json:"last_error"`

	// Published decides whether the gateway listens. A paused route keeps its
	// port reserved and its target, with no listener, so it can be prepared
	// before it goes live. Existing rows became published when the column was
	// added.
	Published bool `gorm:"not null;default:true" json:"published"`
	// PublishedChangedAt and PublishedChangedBy record the last publish or
	// pause. Nil on a route that was never changed.
	PublishedChangedAt *time.Time `json:"published_changed_at"`
	PublishedChangedBy *uuid.UUID `gorm:"type:uuid" json:"published_changed_by"`

	// HostFirewall is computed (not stored): what the gateway's host firewall
	// does with this port, from the host agent's last report.
	HostFirewall *PortFirewall `gorm:"-" json:"host_firewall,omitempty"`

	Organization Organization `gorm:"foreignKey:OrganizationID" json:"-"`
	Project      Project      `gorm:"foreignKey:ProjectID"      json:"-"`
	Service      *Service     `gorm:"foreignKey:ServiceID"      json:"-"`
	Node         *Node        `gorm:"foreignKey:NodeID"         json:"-"`
}

// PortFirewall is what the gateway's host firewall does with a port: open,
// restricted to Sources, blocked, or unknown with a Reason. It never says a
// port is reachable: a firewall at the hosting provider is invisible from the
// host.
type PortFirewall struct {
	State     string     `json:"state"`
	Tool      string     `json:"tool,omitempty"`
	Sources   []string   `json:"sources,omitempty"`
	CheckedAt *time.Time `json:"checked_at,omitempty"`
	Reason    string     `json:"reason,omitempty"`
}

func (TCPRoute) TableName() string { return "tcp_routes" }

// ---------------------------------------------------------------------------
// Deployment History
// ---------------------------------------------------------------------------

type Deployment struct {
	Base
	ServiceID uuid.UUID        `gorm:"type:uuid;not null;index"                    json:"service_id"`
	Status    DeploymentStatus `gorm:"type:varchar(10);not null;default:'pending'" json:"status"`
	Image     string           `json:"image"` // image used for this specific deployment

	// K8s artefacts - stored for auditing and rollback
	AppliedManifest string `gorm:"type:text" json:"applied_manifest"` // K8s YAML applied
	BuildJobName    string `json:"build_job_name"`                    // K8s Job name for the build

	Log        string     `gorm:"type:text" json:"log"`
	DeployedAt *time.Time `json:"deployed_at"`

	// Where the image came from, so a level's board and a service's page can
	// say whether it was built here or promoted from below, and from what.
	// Source is build, promotion, bring_down, rollback or image (a configured
	// image deployed as it is); empty when unknown.
	// SourceBranch and SourceCommit are the build's, carried along when the
	// image moves between levels; FromLevel and FromDeploymentID name the
	// level and deployment a promotion or bring-down took it from.
	Source       string `gorm:"not null;default:''" json:"source,omitempty"`
	SourceBranch string `gorm:"not null;default:''" json:"source_branch,omitempty"`
	SourceCommit string `gorm:"not null;default:''" json:"source_commit,omitempty"`
	// SourceCommitMessage is the commit's subject line.
	SourceCommitMessage string `gorm:"not null;default:''" json:"source_commit_message,omitempty"`
	// StackFacts is what the build found out about the app, as JSON: its
	// language, framework, heavy dependencies, a Dockerfile, whether the
	// builder found a start command. Read by the service's hints; empty for
	// deployments that did not build.
	StackFacts string `gorm:"type:text;not null;default:''" json:"-"`
	// Models is the models its pods were started with, as JSON: each one's
	// name, source, revision and path. Written just before they start.
	Models           string     `gorm:"type:text;not null;default:''" json:"-"`
	FromLevel        string     `gorm:"not null;default:''" json:"from_level,omitempty"`
	FromDeploymentID *uuid.UUID `gorm:"type:uuid"           json:"from_deployment_id,omitempty"`
	// ImageRemovedAt is when Image was removed from the registry to keep a
	// service's images to its limit, or found missing there by a rollback.
	// A deployment whose image is gone cannot be rolled back to.
	ImageRemovedAt *time.Time `json:"image_removed_at,omitempty"`

	Service Service `gorm:"foreignKey:ServiceID" json:"-"`
}

// Deployment sources: where a deployment's image came from.
const (
	DeploySourceBuild     = "build"
	DeploySourcePromotion = "promotion"
	DeploySourceBringDown = "bring_down"
	DeploySourceRollback  = "rollback"
	DeploySourceImage     = "image"
	// DeploySourceRedeploy runs the image a service already runs again, for
	// changed variables, without building.
	DeploySourceRedeploy = "redeploy"
	// DeploySourcePassword restarts a database whose password was changed.
	DeploySourcePassword = "password"
)

// ---------------------------------------------------------------------------
// Jobs
// ---------------------------------------------------------------------------

// Job represents a one-shot task (IsCron=false) or a scheduled recurring task (IsCron=true).
// Maps to batch/v1 Job (one-shot) or batch/v1 CronJob (scheduled) in K8s.
type Job struct {
	Base
	ProjectID uuid.UUID  `gorm:"type:uuid;not null;index" json:"project_id"`
	NodeID    *uuid.UUID `gorm:"type:uuid;index"         json:"node_id"` // nil = auto-schedule
	Name      string     `gorm:"not null"                 json:"name"`
	IsCron    bool       `gorm:"not null;default:false"   json:"is_cron"`

	// Source - image only for now; git builds can be added later.
	Image   string `gorm:"not null;default:''" json:"image"`
	Command string `gorm:"not null;default:''" json:"command"` // overrides container CMD; space-separated

	// Runtime resources
	CPURequest    string `gorm:"not null;default:'100m'"  json:"cpu_request"`
	CPULimit      string `gorm:"not null;default:'500m'"  json:"cpu_limit"`
	MemoryRequest string `gorm:"not null;default:'128Mi'" json:"memory_request"`
	MemoryLimit   string `gorm:"not null;default:'512Mi'" json:"memory_limit"`

	// Env vars - AES-256-GCM encrypted, same pattern as Service.EnvVars.
	EnvVars EncryptedString `gorm:"type:text" json:"-"`

	// Cron-only fields (ignored when IsCron=false)
	Schedule          string            `gorm:"not null;default:''"       json:"schedule"` // standard cron: "0 2 * * *"
	ConcurrencyPolicy ConcurrencyPolicy `gorm:"type:varchar(10);not null;default:'Allow'" json:"concurrency_policy"`
	HistoryLimit      int               `gorm:"not null;default:5"        json:"history_limit"` // how many completed JobRuns to retain

	// Status - reflects the most recent run.
	Status    JobStatus  `gorm:"type:varchar(10);not null;default:'idle'" json:"status"`
	LastRunAt *time.Time `json:"last_run_at"`

	// Stable K8s resource name assigned at creation (e.g. "myjob-a3f2b1").
	K8sName string `gorm:"not null;default:''" json:"k8s_name"`

	Project Project  `gorm:"foreignKey:ProjectID"                           json:"-"`
	Node    *Node    `gorm:"foreignKey:NodeID;constraint:OnDelete:SET NULL" json:"-"`
	Runs    []JobRun `gorm:"foreignKey:JobID;constraint:OnDelete:CASCADE"  json:"-"`
}

func (Job) TableName() string { return "jobs" }

// JobRun records a single execution of a Job (analogous to Deployment for services).
type JobRun struct {
	Base
	JobID      uuid.UUID  `gorm:"type:uuid;not null;index"                    json:"job_id"`
	Status     JobStatus  `gorm:"type:varchar(10);not null;default:'pending'" json:"status"`
	StartedAt  *time.Time `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at"`
	Log        string     `gorm:"type:text;not null;default:''"               json:"log"`
	// K8s batch/v1 Job name for this specific run (e.g. "myjob-a3f2b1-1714123456").
	K8sJobName string `gorm:"not null;default:''" json:"k8s_job_name"`

	Job Job `gorm:"foreignKey:JobID" json:"-"`
}

func (JobRun) TableName() string { return "job_runs" }

// ---------------------------------------------------------------------------
// Integrations
// ---------------------------------------------------------------------------

// StorageIntegration holds org-level S3-compatible credentials for backups.
// Credentials are encrypted at rest via EncryptedString.
type StorageIntegration struct {
	Base
	OrganizationID  uuid.UUID       `gorm:"type:uuid;not null;index" json:"organization_id"`
	Name            string          `gorm:"not null"                 json:"name"` // user-given label
	Provider        StorageProvider `gorm:"type:varchar(10);not null" json:"provider"`
	Endpoint        string          `json:"endpoint"` // S3-compatible endpoint URL
	Region          string          `json:"region"`
	Bucket          string          `gorm:"not null"           json:"bucket"`
	AccessKeyID     EncryptedString `gorm:"type:text;not null" json:"-"`
	SecretAccessKey EncryptedString `gorm:"type:text;not null" json:"-"`

	Organization  Organization   `gorm:"foreignKey:OrganizationID"                               json:"-"`
	BackupConfigs []BackupConfig `gorm:"foreignKey:StorageIntegrationID;constraint:OnDelete:CASCADE" json:"-"`
}

func (StorageIntegration) TableName() string { return "storage_integrations" }

// RegistryIntegration holds org-level container registry credentials.
// nil RegistryIntegrationID on BuildConfig = use internal mesh registry.
type RegistryIntegration struct {
	Base
	OrganizationID uuid.UUID        `gorm:"type:uuid;not null;index"  json:"organization_id"`
	Name           string           `gorm:"not null"                  json:"name"`
	Provider       RegistryProvider `gorm:"type:varchar(15);not null" json:"provider"`
	Endpoint       string           `json:"endpoint"`  // custom registry URL
	Namespace      string           `json:"namespace"` // e.g. "ghcr.io/myorg"
	Username       EncryptedString  `gorm:"type:text;not null" json:"-"`
	Password       EncryptedString  `gorm:"type:text;not null" json:"-"` // token for GHCR/ECR

	Organization Organization `gorm:"foreignKey:OrganizationID" json:"-"`
}

func (RegistryIntegration) TableName() string { return "registry_integrations" }

// GitIntegration holds an org-level connection to a Git hosting provider.
// GitHub: each integration is its own GitHub App (manifest flow). Two phases:
//   - Pending (Connected=false): app created on GitHub, InstallationID not yet set
//   - Connected (Connected=true): app installed on a GitHub account/org, InstallationID set
//
// GitLab/Gitea support two auth methods:
//   - PAT:   InstallationID = personal access token (encrypted)
//   - OAuth: OAuthClientID + OAuthClientSecret = OAuth App credentials;
//     InstallationID = OAuth access token (populated after callback)
type GitIntegration struct {
	Base
	OrganizationID uuid.UUID `gorm:"type:uuid;not null;index"   json:"organization_id"`
	// ProjectID reserves the connection for one project and its levels: only
	// they list it, read its repositories and build from it, as a reserved
	// base domain serves only its project. Nil is the organization's.
	ProjectID *uuid.UUID `gorm:"type:uuid;index" json:"project_id,omitempty"`
	Project   *Project   `gorm:"foreignKey:ProjectID;constraint:OnDelete:CASCADE" json:"-"`
	// CreatedBy is who made the connection, shown beside it.
	CreatedBy         *uuid.UUID      `gorm:"type:uuid" json:"created_by,omitempty"`
	Provider          string          `gorm:"type:varchar(15);not null"  json:"provider"`    // "github" | "gitlab" | "gitea" | "bitbucket"
	AuthMethod        string          `gorm:"not null;default:'pat'"     json:"auth_method"` // "app" | "pat" | "oauth"
	Name              string          `gorm:"not null"                   json:"name"`
	InstallationID    EncryptedString `gorm:"type:text"                  json:"-"`                // GitHub: installation_id; GitLab/Gitea PAT: token; GitLab/Gitea OAuth: access token
	BaseURL           string          `gorm:"not null;default:''"        json:"base_url"`         // empty = hosted (github.com / gitlab.com); self-hosted URL otherwise
	OAuthClientID     string          `gorm:"not null;default:''"        json:"-"`                // GitLab/Gitea OAuth App client_id
	OAuthClientSecret EncryptedString `gorm:"type:text"                  json:"-"`                // GitLab/Gitea OAuth App client_secret
	OAuthRedirectURI  string          `gorm:"not null;default:''"        json:"-"`                // redirect_uri used when initiating the OAuth flow — must match callback
	OAuthRefreshToken EncryptedString `gorm:"type:text"                  json:"-"`                // GitLab/Gitea OAuth refresh token (used to renew expired access tokens)
	OAuthTokenExpiry  *time.Time      `gorm:"default:null"               json:"-"`                // when the current access token expires; nil = unknown / PAT
	Groups            string          `gorm:"not null;default:''"        json:"groups,omitempty"` // GitLab: group path; Gitea: org name; Bitbucket: workspace — scopes repo listing

	// WebhookSecret proves a push delivery came from the provider, for every
	// provider that is not a GitHub App (which has its own, below). One secret
	// per integration, shared by the repository hooks created under it.
	WebhookSecret EncryptedString `gorm:"type:text" json:"-"`

	// RegisteredAPIBase is the API address this integration gave its provider:
	// the GitHub App's webhook, callback and setup URLs, or the address the
	// repository push hooks deliver to. It is what the provider will call, so it
	// decides whether a domain can be removed - take the name away and pushes
	// stop arriving, with nothing said. Empty means the install's API_BASE_URL.
	RegisteredAPIBase string `gorm:"not null;default:''" json:"-"`

	// StartedFrom is the platform name the connection was begun from, where
	// the provider's redirects send the browser back to: empty for the
	// console, or a name an edition serves as the console is.
	StartedFrom string `gorm:"not null;default:''" json:"-"`

	// GitHub App credentials (auth_method="app" only). All encrypted at rest.
	GHAppID         string          `gorm:"not null;default:''" json:"-"`
	GHAppSlug       string          `gorm:"not null;default:''" json:"gh_app_slug,omitempty"` // exposed for pending card display
	GHClientID      string          `gorm:"not null;default:''" json:"-"`
	GHClientSecret  EncryptedString `gorm:"type:text"           json:"-"`
	GHPrivateKey    EncryptedString `gorm:"type:text"           json:"-"`
	GHWebhookSecret EncryptedString `gorm:"type:text"           json:"-"`

	// Purpose is what the connection is for: empty for reading repositories
	// to build from, or GitPurposeRunners for a GitHub App that only runs CI
	// jobs on the workspace's machines. A runners App cannot read code, so it
	// is never offered as somewhere to build from.
	Purpose string `gorm:"not null;default:''" json:"purpose,omitempty"`

	// Connected is computed (not stored): true when InstallationID is non-empty.
	// Set by the service layer after loading from DB.
	Connected bool `gorm:"-" json:"connected"`

	Organization Organization `gorm:"foreignKey:OrganizationID" json:"-"`
}

func (GitIntegration) TableName() string { return "git_integrations" }

// ---------------------------------------------------------------------------
// Operations
// ---------------------------------------------------------------------------

// BackupConfig defines an automated backup schedule for a Service.
// Backup execution targets the StorageIntegration's S3-compatible bucket.
type BackupConfig struct {
	Base
	ServiceID            uuid.UUID     `gorm:"type:uuid;not null;index" json:"service_id"`
	StorageIntegrationID uuid.UUID     `gorm:"type:uuid;not null"       json:"storage_integration_id"`
	Schedule             string        `gorm:"not null"                 json:"schedule"` // cron: "0 2 * * *"
	RetentionDays        int           `gorm:"not null;default:30"      json:"retention_days"`
	PathPrefix           string        `json:"path_prefix"` // S3 key prefix for this service
	Enabled              bool          `gorm:"default:true"             json:"enabled"`
	LastBackupAt         *time.Time    `json:"last_backup_at"`
	LastBackupStatus     *BackupStatus `json:"last_backup_status"`
	// RestoreChecks is how often the newest backup is restored into a
	// scratch copy to prove it: daily, weekly, or off. A check can always
	// be asked for.
	RestoreChecks RestoreCheckEvery `gorm:"not null;default:'daily'" json:"restore_checks"`

	Service            Service            `gorm:"foreignKey:ServiceID"            json:"-"`
	StorageIntegration StorageIntegration `gorm:"foreignKey:StorageIntegrationID" json:"-"`
}

func (BackupConfig) TableName() string { return "backup_configs" }

// RestoreCheckEvery is how often a backup config's backups are checked.
type RestoreCheckEvery string

const (
	RestoreChecksDaily  RestoreCheckEvery = "daily"
	RestoreChecksWeekly RestoreCheckEvery = "weekly"
	RestoreChecksOff    RestoreCheckEvery = "off"
)

// RestoreCheckStatus is where a restore check is.
type RestoreCheckStatus string

const (
	RestoreCheckRunning RestoreCheckStatus = "running"
	RestoreCheckPassed  RestoreCheckStatus = "passed"
	RestoreCheckFailed  RestoreCheckStatus = "failed"
)

// RestoreCheck is one backup restored into a scratch copy of its database
// and counted, which proves it brings the data back. The copy is thrown away
// afterwards; the check is kept, so a database shows when its backups were
// last proved.
type RestoreCheck struct {
	Base
	BackupConfigID uuid.UUID `gorm:"type:uuid;not null;index" json:"backup_config_id"`
	ServiceID      uuid.UUID `gorm:"type:uuid;not null;index" json:"service_id"`
	// Key is the backup restored; BackupAt when it was taken, and Bytes its
	// size in storage.
	Key      string    `gorm:"not null" json:"key"`
	BackupAt time.Time `json:"backup_at"`
	Bytes    int64     `gorm:"not null;default:0" json:"bytes"`
	// Manual is a check someone asked for; otherwise one taken after a
	// scheduled backup.
	Manual     bool               `gorm:"not null;default:false" json:"manual"`
	Status     RestoreCheckStatus `gorm:"not null" json:"status"`
	StartedAt  time.Time          `json:"started_at"`
	FinishedAt *time.Time         `json:"finished_at"`
	// RestoreSeconds is how long the restore itself took, without starting
	// the copy.
	RestoreSeconds int `gorm:"not null;default:0" json:"restore_seconds"`
	// Tables and Rows are what the restored copy holds: tables and rows,
	// collections and documents, or for Redis no tables and its keys. Rows
	// is the database's own estimate for SQL engines. Null when not counted.
	Tables *int   `json:"tables"`
	Rows   *int64 `json:"rows"`
	// Error is why a check failed, in the database's own words where it gave
	// any.
	Error string `gorm:"not null;default:''" json:"error"`
}

func (RestoreCheck) TableName() string { return "restore_checks" }

// GitPurposeRunners marks a GitHub App made to run CI jobs (GitIntegration.Purpose).
const GitPurposeRunners = "runners"

// RunnerPool keeps up to MaxConcurrent ephemeral CI runners for a GitHub
// organisation (or one repository), on the workspace's machines. GitHub knows
// it as a runner scale set named Name, which workflows ask for with
// runs-on: <Name>, and tells the pool's listener how many jobs it has.
type RunnerPool struct {
	Base
	OrganizationID uuid.UUID `gorm:"type:uuid;not null;index" json:"organization_id"`
	// Name is unique in the organisation and is the scale set's name and label.
	Name string `gorm:"not null" json:"name"`
	// GitIntegrationID is the runners App that registers the pool's runners.
	GitIntegrationID uuid.UUID `gorm:"type:uuid;not null;index" json:"git_integration_id"`
	// Owner is the GitHub organisation, Repo a repository of it or empty for
	// the whole organisation.
	Owner string `gorm:"not null" json:"owner"`
	Repo  string `gorm:"not null;default:''" json:"repo"`
	// ScaleSetID is GitHub's id for the scale set, 0 until it exists.
	ScaleSetID int `gorm:"not null;default:0" json:"scale_set_id"`
	// MaxConcurrent is the most runners at once, told to GitHub on every poll
	// so it assigns no more.
	MaxConcurrent int `gorm:"not null;default:2" json:"max_concurrent"`
	// Nodes are the machines the pool's runners may run on, by their cluster
	// names; empty is any machine that runs workloads.
	Nodes []string `gorm:"serializer:json;type:text;not null;default:'[]'" json:"nodes"`
	// Size is what each runner reserves: small, standard or large.
	Size string `gorm:"not null;default:'standard'" json:"size"`
	// Image is the runner image; empty is the default one.
	Image string `gorm:"not null;default:''" json:"image"`
	// Sandboxed runs runners in the sandboxed runtime.
	Sandboxed bool `gorm:"not null;default:false" json:"sandboxed"`
	Enabled   bool `gorm:"not null;default:true" json:"enabled"`
	// LastError is why the listener last failed, empty while it is well, with
	// LastErrorAt; shown on the pool as the reason nothing runs.
	LastError   string     `gorm:"not null;default:''" json:"last_error"`
	LastErrorAt *time.Time `json:"last_error_at,omitempty"`

	Organization Organization `gorm:"foreignKey:OrganizationID;constraint:OnDelete:CASCADE" json:"-"`
}

func (RunnerPool) TableName() string { return "runner_pools" }

// RunnerJob is one CI job a pool was given, written from GitHub's messages as
// it is assigned, starts and finishes: the pool's history.
type RunnerJob struct {
	Base
	PoolID uuid.UUID `gorm:"type:uuid;not null;index" json:"pool_id"`
	// JobID is GitHub's id for the job, the same in each of its messages;
	// unique per pool, so a message delivered twice writes once.
	JobID string `gorm:"not null;default:''" json:"job_id"`
	// RunnerRequestID is GitHub's id for the job's request for a runner,
	// which GitHub sends as 0 in some messages.
	RunnerRequestID int64  `gorm:"not null;default:0" json:"runner_request_id"`
	Owner           string `gorm:"not null;default:''" json:"owner"`
	Repo            string `gorm:"not null;default:''" json:"repo"`
	WorkflowRef     string `gorm:"not null;default:''" json:"workflow_ref"`
	JobName         string `gorm:"not null;default:''" json:"job_name"`
	WorkflowRunID   int64  `gorm:"not null;default:0" json:"workflow_run_id"`
	Event           string `gorm:"not null;default:''" json:"event"`
	// RunnerName is the runner that took it, and NodeName the machine that
	// runner ran on, once known.
	RunnerName string `gorm:"not null;default:''" json:"runner_name"`
	NodeName   string `gorm:"not null;default:''" json:"node_name"`
	// RunnerState is, for an open job GitHub has not yet said started, what
	// the pool's runners are doing now: "starting" or "running". GitHub tells
	// a short job's start only with its end, so the cluster says it sooner.
	// Not stored.
	RunnerState string `gorm:"-" json:"runner_state,omitempty"`
	// Result is GitHub's (succeeded, failed, canceled, ...); empty until the
	// job finishes.
	Result     string     `gorm:"not null;default:''" json:"result"`
	QueuedAt   *time.Time `json:"queued_at,omitempty"`
	StartedAt  *time.Time `json:"started_at,omitempty"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`

	Pool RunnerPool `gorm:"foreignKey:PoolID;constraint:OnDelete:CASCADE" json:"-"`
}

func (RunnerJob) TableName() string { return "runner_jobs" }

// VolumeBackupConfig defines an automated backup schedule for a Volume (PVC → S3).
// At most one config per volume (uniqueIndex on volume_id).
type VolumeBackupConfig struct {
	Base
	VolumeID             uuid.UUID     `gorm:"type:uuid;not null;uniqueIndex" json:"volume_id"`
	StorageIntegrationID uuid.UUID     `gorm:"type:uuid;not null"             json:"storage_integration_id"`
	Schedule             string        `gorm:"not null"                       json:"schedule"`
	RetentionDays        int           `gorm:"not null;default:30"            json:"retention_days"`
	PathPrefix           string        `json:"path_prefix"`
	Enabled              bool          `gorm:"not null"                       json:"enabled"` // no gorm default, see ServicePort
	LastBackupAt         *time.Time    `json:"last_backup_at"`
	LastBackupStatus     *BackupStatus `json:"last_backup_status"`
}

func (VolumeBackupConfig) TableName() string { return "volume_backup_configs" }

// SystemBackupConfig defines a scheduled backup of Meshploy's own database for an org.
// At most one row per org (uniqueIndex on organization_id).
type SystemBackupConfig struct {
	Base
	OrganizationID       uuid.UUID     `gorm:"type:uuid;not null;uniqueIndex" json:"organization_id"`
	StorageIntegrationID uuid.UUID     `gorm:"type:uuid;not null"             json:"storage_integration_id"`
	Schedule             string        `gorm:"not null"                       json:"schedule"`
	RetentionDays        int           `gorm:"not null;default:30"            json:"retention_days"`
	PathPrefix           string        `json:"path_prefix"`
	Enabled              bool          `gorm:"not null"                       json:"enabled"` // no gorm default, see ServicePort
	LastBackupAt         *time.Time    `json:"last_backup_at"`
	LastBackupStatus     *BackupStatus `json:"last_backup_status"`

	Organization       Organization       `gorm:"foreignKey:OrganizationID"       json:"-"`
	StorageIntegration StorageIntegration `gorm:"foreignKey:StorageIntegrationID" json:"-"`
}

func (SystemBackupConfig) TableName() string { return "system_backup_configs" }

// NotificationChannel defines a webhook/email destination for org-level events.
// Config JSONB schema depends on Type:
//
//	slack/discord: {"webhook_url": "https://..."}
//	email:         {"address": "ops@company.com"}
//	webhook:       {"url": "https://...", "secret": "..."}
//
// Events JSONB is an array of event strings:
//
//	"deploy.success" | "deploy.failed" | "node.offline" |
//	"backup.success" | "backup.failed"
type NotificationChannel struct {
	Base
	OrganizationID uuid.UUID               `gorm:"type:uuid;not null;index"  json:"organization_id"`
	Name           string                  `gorm:"not null"                  json:"name"`
	Type           NotificationChannelType `gorm:"type:varchar(10);not null" json:"type"`
	Config         JSONObject              `gorm:"type:jsonb;not null;default:'{}'" json:"config"`
	Events         StringArray             `gorm:"type:jsonb;not null;default:'[]'" json:"events"`
	Enabled        bool                    `gorm:"default:true"              json:"enabled"`

	// LastDelivery and FailingStreak are computed (not stored): the latest
	// attempt, and how many attempts in a row have failed since the last one
	// that worked.
	LastDelivery  *NotificationDelivery `gorm:"-" json:"last_delivery"`
	FailingStreak int                   `gorm:"-" json:"failing_streak"`

	Organization Organization `gorm:"foreignKey:OrganizationID" json:"-"`
}

func (NotificationChannel) TableName() string { return "notification_channels" }

// NotificationDelivery is one attempt to send an event to a channel: a
// dispatch, a test, or a retry. It keeps the event's data so a failed attempt
// can be sent again, and never the channel's config, so no webhook URL or
// address is copied. Pruned after 30 days.
type NotificationDelivery struct {
	Base
	OrganizationID uuid.UUID  `gorm:"type:uuid;not null;index"                       json:"organization_id"`
	ChannelID      uuid.UUID  `gorm:"type:uuid;not null"                            json:"channel_id"`
	Event          string     `gorm:"not null"                                       json:"event"`
	Data           JSONObject `gorm:"type:jsonb;not null;default:'{}'"               json:"data"`
	Success        bool       `gorm:"not null"                                       json:"success"`
	Error          string     `gorm:"type:text;not null;default:''"                  json:"error"`
	Test           bool       `gorm:"not null;default:false"                         json:"test"`
	// RetryOf is the attempt this one sent again, when it is a retry.
	RetryOf *uuid.UUID `gorm:"type:uuid" json:"retry_of,omitempty"`
}

func (NotificationDelivery) TableName() string { return "notification_deliveries" }

// OrgEmailConfig stores the outbound SMTP provider for an org (singleton).
// Email notification channels reference this config when sending alerts.
// Password is AES-256-GCM encrypted at rest.
type OrgEmailConfig struct {
	Base
	OrganizationID uuid.UUID       `gorm:"type:uuid;uniqueIndex;not null" json:"organization_id"`
	Host           string          `gorm:"not null"                       json:"host"`
	Port           int             `gorm:"not null;default:587"           json:"port"`
	Username       string          `gorm:"not null"                       json:"username"`
	Password       EncryptedString `gorm:"type:text"                      json:"-"`
	FromAddress    string          `gorm:"not null"                       json:"from_address"`
	FromName       string          `gorm:"not null;default:''"            json:"from_name"`
	UseTLS         bool            `gorm:"not null"                       json:"use_tls"` // no gorm default, see ServicePort

	Organization Organization `gorm:"foreignKey:OrganizationID" json:"-"`
}

func (OrgEmailConfig) TableName() string { return "org_email_configs" }

// ---------------------------------------------------------------------------
// Invitations
// ---------------------------------------------------------------------------

// OrgInvitation is a one-time invite link sent to a new user.
// The token is a random 64-char hex string embedded in the invite URL.
// AcceptedAt is set when the user registers via the invite; nil = pending.
type OrgInvitation struct {
	Base
	OrgID      uuid.UUID  `gorm:"type:uuid;not null;index"                   json:"org_id"`
	Email      string     `gorm:"type:varchar(255);not null;index"           json:"email"`
	Role       MemberRole `gorm:"type:varchar(10);not null;default:'member'" json:"role"`
	Token      string     `gorm:"type:varchar(64);not null;uniqueIndex"      json:"-"`
	InvitedBy  uuid.UUID  `gorm:"type:uuid;not null"                         json:"invited_by"`
	ExpiresAt  time.Time  `json:"expires_at"`
	AcceptedAt *time.Time `json:"accepted_at"`
	// EmailedAt is when the link was last emailed to Email. The link of one
	// that was is shown to nobody else.
	EmailedAt *time.Time `json:"emailed_at"`

	Organization Organization `gorm:"foreignKey:OrgID;constraint:OnDelete:CASCADE" json:"-"`
}

func (OrgInvitation) TableName() string { return "org_invitations" }

// ---------------------------------------------------------------------------
// Templates
// ---------------------------------------------------------------------------

// Template represents a 1-click deployment blueprint.
// Official templates (is_official=true) are shipped by Meshploy; OrganizationID is null.
// User templates (is_official=false) are private to an org.
//
// Manifest JSONB describes the services/configs to instantiate - think of it
// as a Meshploy-flavoured Compose/Helm values file resolved by the API at
// deploy time.
type Template struct {
	Base
	OrganizationID *uuid.UUID       `gorm:"type:uuid;index"           json:"organization_id"` // null = official
	Name           string           `gorm:"not null"                  json:"name"`
	Description    string           `json:"description"`
	Category       TemplateCategory `gorm:"type:varchar(15);not null" json:"category"`
	IconURL        string           `json:"icon_url"`
	Manifest       JSONObject       `gorm:"type:jsonb;not null;default:'{}'" json:"manifest"`
	DefaultEnvVars EnvVarsMap       `gorm:"type:jsonb;default:'{}'"          json:"default_env_vars"`
	IsOfficial     bool             `gorm:"default:false"             json:"is_official"`
	// Official-only: points to the public manifest registry entry
	SourceURL string `json:"source_url"`
	Version   string `json:"version"`

	Organization *Organization `gorm:"foreignKey:OrganizationID" json:"-"`
}

// EdgeFallback is where the gateway's proxy sends a request for a hostname it
// has no published route for, while a migration is taking over from another
// platform: that platform's own edge, moved to a side port when Meshploy's
// took 80 and 443. The domains still served there keep working exactly as
// they did, and each one moves over the moment Meshploy publishes a route for
// it - a published route always wins. One row at most; none outside a
// migration.
type EdgeFallback struct {
	Base
	// Upstream is host:port of the old edge's HTTP entrypoint, reached plainly
	// from the gateway: TLS ends at Meshploy's Caddy.
	Upstream string `gorm:"not null" json:"upstream"`
	// Hostnames are the domains the old edge still serves. Only these go to
	// it, and only these get certificates for it.
	Hostnames StringArray `gorm:"type:jsonb;not null;default:'[]'" json:"hostnames"`
}

func (EdgeFallback) TableName() string { return "edge_fallbacks" }
