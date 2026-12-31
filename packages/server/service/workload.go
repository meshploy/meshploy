package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"maps"
	"math"
	"path"
	"strings"
	"sync/atomic"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"github.com/meshploy/packages/db"
	appk8s "github.com/meshploy/packages/server/k8s"
	"github.com/meshploy/packages/server/templates"
	"gorm.io/gorm"
	"k8s.io/client-go/kubernetes"
)

type WorkloadService struct {
	db        *gorm.DB
	k8s       kubernetes.Interface // nil when K8s is not configured
	varGroups *VariableGroupService
	// tcpRoutes re-resolves a route whose target moved. Assigned after
	// construction in service.New.
	tcpRoutes *TCPRouteService
	// notif reports a service the reconciler finds has changed state on its
	// own, which no deploy path can report. Assigned after construction.
	notif *NotificationService
	// git creates the repository hook that makes deploy-on-push work for the
	// providers that keep hooks per repository. Assigned after construction.
	git *GitIntegrationService
	// catalog knows the security holes in the apps it lists. Assigned after
	// construction; nil gives no such hints.
	catalog templates.Catalog
	// nodePortMeshOnly records whether this cluster binds NodePorts to the mesh
	// range alone. Reported with a database's config so the console can say
	// what exposing it actually exposes.
	nodePortMeshOnly atomic.Bool
	// deployment re-applies a service's K8s Deployment from its current DB
	// config. Assigned after construction in service.New because the two
	// services reference each other.
	deployment *DeploymentService
}

// PortInput describes one port the caller wants to expose.
type PortInput struct {
	Name      string // e.g. "http", "grpc" — must be unique per service
	Port      int    // container port
	IsHTTP    bool   // speaks HTTP/1.1 (proxy-routable)
	IsPrimary bool   // exactly one per service should be true
	IsPublic  bool   // gets a K8s NodePort
	// PublishAddress and PublishPort: published on this one host address and
	// port, as a compose file can; see db.ServicePort.
	PublishAddress string
	PublishPort    int
}

type CreateWorkloadInput struct {
	Name    string
	Image   string
	NodeID  *uuid.UUID  // nil = let K3s schedule
	StackID *uuid.UUID  // nil = not part of a stack
	EnvVars string      // raw .env block, stored as EncryptedString
	Ports   []PortInput // at least one required; first is used as primary if none flagged
	Command []string    // replaces the image's ENTRYPOINT; empty keeps it
	Args    []string    // replaces the image's CMD; empty keeps it

	// PullRegistryIntegrationID - credentials for pulling a private runtime image.
	// Set at create time for image-source services; nil = public image.
	PullRegistryIntegrationID *uuid.UUID

	// K8s resource spec - optional, defaults applied by the model
	CPURequest    string
	CPULimit      string
	MemoryRequest string
	MemoryLimit   string
	Replicas      int

	// Optional build config - when GitRepo is set, a BuildConfig row is
	// created alongside the Service in the same transaction.
	GitIntegrationID *uuid.UUID
	GitRepo          string
	// FromUpload makes the build config without a repository, for a folder
	// uploaded afterwards (DeploymentService.UploadSource).
	FromUpload     bool
	Branch         string
	Builder        db.BuilderType
	DockerfilePath string
	RootDir        string // the app's folder in the repository; "" is its root
	// WorkspaceBuild builds RootDir's app from the repository's root, as an
	// app using its JavaScript workspace's packages needs.
	WorkspaceBuild        bool
	BuildEnvVars          string   // KEY=VALUE lines; "" = none
	WatchPaths            []string // nil = the app's folder, or every push for the root
	InstallCommand        string   // "" = the builder's own
	BuildCommand          string   // "" = the builder's own
	StartCommand          string   // "" = the image's own
	RegistryIntegrationID *uuid.UUID
	BuilderNode           string // "" = auto-schedule on any builder node
	BuilderCPURequest     string // "" = default (250m)
	BuilderMemoryRequest  string // "" = default (1Gi)
	BuilderCPULimit       string // "" = no cap
	BuilderMemoryLimit    string // "" = 4Gi, or the request when larger

	// Database-specific fields - used when Type == "database"
	Type       db.ServiceType
	Engine     db.DatabaseEngine
	Version    string
	StorageGB  int
	DBName     string
	DBUser     string
	DBPassword string

	// Healthcheck probe fields (from compose healthcheck: or API input)
	HealthcheckCmd             string
	HealthcheckIntervalSecs    int32
	HealthcheckTimeoutSecs     int32
	HealthcheckRetries         int32
	HealthcheckStartPeriodSecs int32
}

// StackName is the name of the stack a service belongs to, or "": shown
// beside the service to someone who may not open the stack itself.
func (s *WorkloadService) StackName(ctx context.Context, service *db.Service) string {
	if service.StackID == nil {
		return ""
	}
	var name string
	s.db.WithContext(ctx).Model(&db.Stack{}).Where("id = ?", *service.StackID).Pluck("name", &name)
	return name
}

func (s *WorkloadService) List(ctx context.Context, projectID uuid.UUID) ([]db.Service, error) {
	services := make([]db.Service, 0)
	err := s.db.WithContext(ctx).Preload("Ports").Where("project_id = ?", projectID).Find(&services).Error
	return services, err
}

// Get fetches a service scoped to its project - use this in handler layer.
func (s *WorkloadService) Get(ctx context.Context, serviceID, projectID uuid.UUID) (*db.Service, error) {
	var service db.Service
	err := s.db.WithContext(ctx).Preload("Ports").
		First(&service, "id = ? AND project_id = ?", serviceID, projectID).Error
	return &service, err
}

// getByID fetches a service by ID only - for internal use within the service layer.
func (s *WorkloadService) getByID(ctx context.Context, serviceID uuid.UUID) (*db.Service, error) {
	var service db.Service
	err := s.db.WithContext(ctx).Preload("Ports").First(&service, "id = ?", serviceID).Error
	return &service, err
}

// setResources copies the resource settings a caller gave onto a new service.
// Each is optional: an empty one leaves the column default in place, which is
// what the console sends when the user names none.
func setResources(service *db.Service, in CreateWorkloadInput) {
	if in.CPURequest != "" {
		service.CPURequest = in.CPURequest
	}
	if in.CPULimit != "" {
		service.CPULimit = in.CPULimit
	}
	if in.MemoryRequest != "" {
		service.MemoryRequest = in.MemoryRequest
	}
	if in.MemoryLimit != "" {
		service.MemoryLimit = in.MemoryLimit
	}
}

// defaultDBVersion is the version a managed database gets when none is given:
// the newest release with long support, as the console's version picker
// recommends (apps/web/src/lib/db-versions.ts). Only new databases take it; an
// existing one keeps its image.
func defaultDBVersion(engine db.DatabaseEngine) string {
	switch engine {
	case db.DatabasePostgres:
		return "18"
	case db.DatabaseMySQL:
		return "9.7"
	case db.DatabaseRedis:
		return "8"
	case db.DatabaseMongoDB:
		return "8"
	case db.DatabaseDragonfly:
		return "v1.40.2"
	case db.DatabaseClickHouse:
		return "26.8"
	}
	return ""
}

// stackDBVersion is the version a stack's database is made at: the one its
// block names, else the tag of the compose image when that is the engine's own
// image (image: redis:7 is Redis 7), else "" for the default. A compose file
// that names the image has chosen its version, and the database it gets must
// be the one it named.
func stackDBVersion(engine db.DatabaseEngine, declared, composeImage string) string {
	if declared != "" || composeImage == "" {
		return declared
	}
	want, _ := dbDefaults(engine, "x")
	want = strings.TrimSuffix(want, ":x")
	name, tag := composeImage, ""
	if i := strings.LastIndexByte(composeImage, ':'); i > strings.LastIndexByte(composeImage, '/') {
		name, tag = composeImage[:i], composeImage[i+1:]
	}
	if strings.Contains(name, "@") {
		return ""
	}
	for _, prefix := range []string{"docker.io/library/", "docker.io/", "library/"} {
		name = strings.TrimPrefix(name, prefix)
	}
	if name != want {
		return ""
	}
	return tag
}

// dbDefaults returns the default image, port, and storage for a managed-database engine.
func dbDefaults(engine db.DatabaseEngine, version string) (image string, port int) {
	if version == "" {
		version = defaultDBVersion(engine)
	}
	switch engine {
	case db.DatabasePostgres:
		return "postgres:" + version, 5432
	case db.DatabaseMySQL:
		return "mysql:" + version, 3306
	case db.DatabaseRedis:
		return "redis:" + version, 6379
	case db.DatabaseMongoDB:
		return "mongo:" + version, 27017
	case db.DatabaseDragonfly:
		return "docker.dragonflydb.io/dragonflydb/dragonfly:" + version, 6379
	case db.DatabaseClickHouse:
		return "clickhouse/clickhouse-server:" + version, 9000
	default:
		return "postgres:" + version, 5432
	}
}

func (s *WorkloadService) Create(ctx context.Context, projectID uuid.UUID, in CreateWorkloadInput) (*db.Service, error) {
	// Quota is metered per org; resolve it from the project. Runs before the
	// database branch so both service kinds are metered.
	var proj db.Project
	if err := s.db.WithContext(ctx).Select("organization_id").First(&proj, "id = ?", projectID).Error; err != nil {
		return nil, err
	}
	if err := checkQuota(ctx, proj.OrganizationID, QuotaService); err != nil {
		return nil, err
	}

	if err := schedulable(ctx, s.db, projectID, in.NodeID); err != nil {
		return nil, err
	}
	if err := builderPinnable(ctx, s.db, s.k8s, projectID, in.BuilderNode); err != nil {
		return nil, err
	}
	for _, registry := range []*uuid.UUID{in.RegistryIntegrationID, in.PullRegistryIntegrationID} {
		if err := registryScope.inOrg(ctx, s.db, proj.OrganizationID, registry, "registry integration"); err != nil {
			return nil, err
		}
	}
	if in.Type == db.ServiceTypeDatabase {
		return s.createDatabase(ctx, projectID, in)
	}
	if err := checkProjectQuota(ctx, s.db, projectID, QuotaService, 0); err != nil {
		return nil, err
	}

	replicas := in.Replicas
	if replicas == 0 {
		replicas = 1
	}

	// Default to a single HTTP port 3000 when the caller provides none.
	ports := in.Ports
	if len(ports) == 0 {
		ports = []PortInput{{Name: "http", Port: 3000, IsHTTP: true, IsPrimary: true, IsPublic: true}}
	}
	// Ensure exactly one primary is marked.
	hasPrimary := false
	for _, p := range ports {
		if p.IsPrimary {
			hasPrimary = true
			break
		}
	}
	if !hasPrimary {
		ports[0].IsPrimary = true
	}

	service := &db.Service{
		ProjectID:                  projectID,
		NodeID:                     in.NodeID,
		StackID:                    in.StackID,
		Name:                       in.Name,
		Slug:                       s.allocateSlug(ctx, projectID, in.Name),
		Type:                       db.ServiceTypeApplication,
		Image:                      in.Image,
		PullRegistryIntegrationID:  in.PullRegistryIntegrationID,
		Status:                     db.ServiceStopped,
		Replicas:                   replicas,
		EnvVars:                    db.EncryptedString(in.EnvVars),
		HealthcheckCmd:             in.HealthcheckCmd,
		HealthcheckIntervalSecs:    in.HealthcheckIntervalSecs,
		HealthcheckTimeoutSecs:     in.HealthcheckTimeoutSecs,
		HealthcheckRetries:         in.HealthcheckRetries,
		HealthcheckStartPeriodSecs: in.HealthcheckStartPeriodSecs,
		Command:                    in.Command,
		Args:                       in.Args,
		StartCommand:               strings.TrimSpace(in.StartCommand),
	}
	// An empty resource setting keeps the column default. Leaving these out
	// entirely ran a service on the defaults until something updated it, even
	// when its stack spec asked for more.
	setResources(service, in)

	if in.GitRepo != "" || in.FromUpload {
		if err := validateBuilderResources(in.BuilderCPURequest, in.BuilderCPULimit, in.BuilderMemoryRequest, in.BuilderMemoryLimit); err != nil {
			return nil, err
		}
	}

	if err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(service).Error; err != nil {
			return err
		}
		for _, pi := range ports {
			sp := &db.ServicePort{
				ServiceID: service.ID,
				Name:      pi.Name,
				Port:      pi.Port,
				IsHTTP:    pi.IsHTTP,
				IsPrimary: pi.IsPrimary,
				IsPublic:  pi.IsPublic,

				PublishAddress: pi.PublishAddress,
				PublishPort:    pi.PublishPort,
			}
			if err := tx.Create(sp).Error; err != nil {
				return err
			}
			service.Ports = append(service.Ports, *sp)
		}
		if in.GitRepo == "" && !in.FromUpload {
			return nil
		}
		builder := db.Builder(in.Builder)
		branch := in.Branch
		if branch == "" {
			branch = "main"
		}
		dockerfilePath := in.DockerfilePath
		if dockerfilePath == "" {
			dockerfilePath = "Dockerfile"
		}
		rootDir, err := BuildFolder(in.RootDir)
		if err != nil {
			return err
		}
		// An app in a folder of the repository deploys on a push that changed
		// that folder, not on every push to its neighbours.
		var watch db.StringArray
		if rootDir != "." {
			watch = db.StringArray{rootDir}
		}
		if in.WatchPaths != nil {
			watch = db.StringArray{}
			for _, p := range in.WatchPaths {
				if p = strings.Trim(strings.TrimSpace(p), "/"); p != "" {
					watch = append(watch, p)
				}
			}
		}
		deployToken, err := generateDeployToken()
		if err != nil {
			return err
		}
		bc := &db.BuildConfig{
			ServiceID:             service.ID,
			GitIntegrationID:      in.GitIntegrationID,
			Builder:               builder,
			GitRepo:               in.GitRepo,
			Branch:                branch,
			RootDir:               rootDir,
			WorkspaceBuild:        in.WorkspaceBuild && rootDir != ".",
			BuildEnvVars:          db.EncryptedString(in.BuildEnvVars),
			WatchPaths:            watch,
			DockerfilePath:        dockerfilePath,
			InstallCommand:        strings.TrimSpace(in.InstallCommand),
			BuildCommand:          strings.TrimSpace(in.BuildCommand),
			RegistryIntegrationID: in.RegistryIntegrationID,
			BuilderNode:           in.BuilderNode,
			BuilderCPURequest:     in.BuilderCPURequest,
			BuilderMemoryRequest:  in.BuilderMemoryRequest,
			BuilderCPULimit:       in.BuilderCPULimit,
			BuilderMemoryLimit:    in.BuilderMemoryLimit,
			DeployToken:           db.EncryptedString(deployToken),
			// A service made on its own keeps its last images for rollback,
			// not every image it ever builds.
			RollbackEnabled: true,
			ImageRetention:  db.DefaultImageRetention,
			// Deploys on push when a connected repository can report one, as a
			// build configuration saved later does (UpsertBuildConfig).
			AutoDeploy: in.GitIntegrationID != nil && in.GitRepo != "",
		}
		return tx.Create(bc).Error
	}); err != nil {
		return nil, err
	}
	if in.GitIntegrationID != nil && in.GitRepo != "" && s.git != nil {
		// GitHub's App already delivers every push; the other providers need a
		// hook on the repository, asked for by its first service.
		s.git.ensurePushHookQuietly(*in.GitIntegrationID, in.GitRepo)
	}
	// Create system-managed variable group (best-effort; don't fail the service creation)
	if s.varGroups != nil {
		var proj db.Project
		if err := s.db.WithContext(ctx).Select("slug").First(&proj, "id = ?", projectID).Error; err == nil {
			_ = s.varGroups.UpsertSystemGroup(ctx, service, proj.Slug)
		}
	}
	return service, nil
}

// dbSlug generates a stable K8s resource name: {slugify(name)}-{6 random hex chars}.
func dbSlug(name string) string {
	b := make([]byte, 3)
	_, _ = rand.Read(b)
	base := strings.ToLower(name)
	base = strings.NewReplacer(" ", "-", "_", "-").Replace(base)
	return base + "-" + hex.EncodeToString(b)
}

// allocateSlug returns the Kubernetes object name for a new application
// service: the plain slug when it is free in the project, and the slug plus a
// random suffix when it is not.
//
// The namespace is the project, so two services sharing a name resolve to one
// Deployment - deploying the same template twice would have had the second
// silently overwrite the first, and adopt its volume. Suffixing only on
// collision keeps the ordinary single-instance case addressable as plain "zot"
// rather than making every workload carry a suffix nobody needs.
//
// The check is a read-then-write and so races with a concurrent create of the
// same name. Losing that race costs a suffix, not correctness: both rows get
// distinct slugs on the retry, and the caller sees no error.
func (s *WorkloadService) allocateSlug(ctx context.Context, projectID uuid.UUID, name string) string {
	base := slugify(name)
	if base == "" {
		base = "service"
	}
	for attempt := 0; attempt < 5; attempt++ {
		candidate := base
		if attempt > 0 {
			b := make([]byte, 3)
			_, _ = rand.Read(b)
			candidate = base + "-" + hex.EncodeToString(b)
		}
		if !s.slugTaken(ctx, projectID, candidate) {
			return candidate
		}
	}
	// Five collisions on a 24-bit suffix is not chance; fall through with one
	// more rather than looping forever.
	b := make([]byte, 3)
	_, _ = rand.Read(b)
	return base + "-" + hex.EncodeToString(b)
}

// slugTaken reports whether a project already uses a Kubernetes name, checking
// both the stored slug and the legacy fallback so a pre-slug service still
// blocks the name it actually occupies in the cluster.
func (s *WorkloadService) slugTaken(ctx context.Context, projectID uuid.UUID, candidate string) bool {
	var rows []db.Service
	if err := s.db.WithContext(ctx).
		Select("name", "slug").
		Where("project_id = ?", projectID).Find(&rows).Error; err != nil {
		// Unknown is not free: a suffix costs nothing, a collision costs a
		// running workload.
		return true
	}
	for i := range rows {
		existing := rows[i].Slug
		if existing == "" {
			existing = slugify(rows[i].Name)
		}
		if existing == candidate {
			return true
		}
	}
	return false
}

func (s *WorkloadService) createDatabase(ctx context.Context, projectID uuid.UUID, in CreateWorkloadInput) (*db.Service, error) {
	if in.Engine == "" {
		in.Engine = db.DatabasePostgres
	}
	// An unknown engine is refused, naming the ones that exist, rather than
	// falling through to an image that can never pull ("postgres:").
	if defaultDBVersion(in.Engine) == "" {
		return nil, huma.Error422UnprocessableEntity(fmt.Sprintf(
			"%q is not a database engine Meshploy manages: postgres, mysql, redis, mongodb, dragonfly or clickhouse", in.Engine))
	}
	image, port := dbDefaults(in.Engine, in.Version)
	version := in.Version
	if version == "" {
		version = defaultDBVersion(in.Engine)
	}
	storageGB := in.StorageGB
	if storageGB == 0 {
		storageGB = storageDefault(ctx, s.db, projectID, defaultDBStorageGB)
	}
	if err := checkProjectQuota(ctx, s.db, projectID, QuotaDatabase, storageGB); err != nil {
		return nil, err
	}
	dbName := in.DBName
	if dbName == "" {
		dbName = strings.ToLower(in.Name)
	}
	dbUser := in.DBUser
	if dbUser == "" {
		dbUser = strings.ToLower(in.Name)
	}
	dbPassword := in.DBPassword
	if dbPassword == "" {
		b := make([]byte, 12)
		_, _ = rand.Read(b)
		dbPassword = hex.EncodeToString(b)
	}
	service := &db.Service{
		ProjectID: projectID,
		// Carried through like every other field the caller sets. Dropping it
		// left a stack-created database owned by nothing: it did not appear in
		// its stack's service list, and destroy could not find it to remove.
		StackID:  in.StackID,
		NodeID:   in.NodeID,
		Name:     in.Name,
		Type:     db.ServiceTypeDatabase,
		Image:    image,
		Status:   db.ServiceStopped,
		Replicas: max(in.Replicas, 1),
	}
	setResources(service, in)
	if err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(service).Error; err != nil {
			return err
		}
		// Database gets a single internal-only port (no NodePort, no HTTP routing).
		sp := &db.ServicePort{
			ServiceID: service.ID,
			Name:      "db",
			Port:      port,
			IsHTTP:    false,
			IsPrimary: true,
			IsPublic:  false,
		}
		if err := tx.Create(sp).Error; err != nil {
			return err
		}
		service.Ports = []db.ServicePort{*sp}
		dc := &db.DatabaseConfig{
			ServiceID:  service.ID,
			Engine:     in.Engine,
			Version:    version,
			StorageGB:  storageGB,
			Slug:       dbSlug(in.Name),
			DBName:     dbName,
			DBUser:     dbUser,
			DBPassword: db.EncryptedString(dbPassword),
		}
		return tx.Create(dc).Error
	}); err != nil {
		return nil, err
	}
	if s.varGroups != nil {
		var proj db.Project
		if err := s.db.WithContext(ctx).Select("slug").First(&proj, "id = ?", projectID).Error; err == nil {
			_ = s.varGroups.UpsertSystemGroup(ctx, service, proj.Slug)
		}
	}
	return service, nil
}

func (s *WorkloadService) Start(ctx context.Context, serviceID uuid.UUID) (*db.Service, error) {
	var svc db.Service
	if err := s.db.WithContext(ctx).Preload("Project").First(&svc, "id = ?", serviceID).Error; err != nil {
		return nil, err
	}
	if err := checkProjectHold(ctx, s.db, svc.ProjectID); err != nil {
		return nil, err
	}
	if svc.Image == "" {
		return nil, errors.New("service has never been deployed — trigger a deployment first")
	}
	// Replicas must be at least one for a start to mean anything.
	if svc.Replicas == 0 {
		if err := s.db.WithContext(ctx).Model(&svc).Update("replicas", 1).Error; err != nil {
			return nil, err
		}
		svc.Replicas = 1
	}
	// Starting a service that runs once is running it: once, as a deploy of
	// the image it has, so its outcome and output are recorded like any other.
	if svc.RunOnce && s.k8s != nil && s.deployment != nil {
		if _, err := s.deployment.DeployImage(ctx, serviceID, svc.Image, "Started: running once.", Provenance{Source: db.DeploySourceImage}); err != nil {
			return nil, err
		}
		return s.getByID(ctx, serviceID)
	}
	if s.k8s != nil {
		// Re-apply the whole spec rather than scaling what is already in the
		// cluster. Scaling resurrects whatever K8s happens to hold, which may be
		// a Deployment left behind by a deleted service of the same name, or a
		// spec from before the image, env, node or volumes changed - starting a
		// service must not silently run stale configuration.
		//
		// ReapplyService only acts on a running service, so the status is written
		// first; a failure below rolls it back rather than leaving the row
		// claiming the service runs.
		if err := s.db.WithContext(ctx).Model(&svc).Update("status", db.ServiceRunning).Error; err != nil {
			return nil, err
		}
		if s.deployment == nil {
			return nil, errors.New("deployment service unavailable")
		}
		if err := s.deployment.ReapplyService(ctx, serviceID); err != nil {
			_ = s.db.WithContext(ctx).Model(&svc).Update("status", db.ServiceStopped).Error
			return nil, err
		}
	}
	if err := s.db.WithContext(ctx).Model(&svc).Update("status", db.ServiceRunning).Error; err != nil {
		return nil, err
	}
	return s.getByID(ctx, serviceID)
}

func (s *WorkloadService) Stop(ctx context.Context, serviceID uuid.UUID) (*db.Service, error) {
	var svc db.Service
	if err := s.db.WithContext(ctx).Preload("Project").First(&svc, "id = ?", serviceID).Error; err != nil {
		return nil, err
	}
	if s.k8s != nil {
		// Its pod goes, and its logs with it: what it wrote last is kept for
		// the Logs tab, which is where someone looks for why they stopped it.
		if s.deployment != nil {
			s.deployment.KeepLastLogs(ctx, serviceID)
		}
		if err := appk8s.ScaleDeployment(ctx, s.k8s, s.k8sName(ctx, &svc), svc.Project.Slug, 0); err != nil {
			return nil, err
		}
	}
	if err := s.db.WithContext(ctx).Model(&svc).Update("status", db.ServiceStopped).Error; err != nil {
		return nil, err
	}
	return s.getByID(ctx, serviceID)
}

func (s *WorkloadService) GetDatabaseConfig(ctx context.Context, serviceID uuid.UUID) (*db.DatabaseConfig, error) {
	var dc db.DatabaseConfig
	err := s.db.WithContext(ctx).Where("service_id = ?", serviceID).First(&dc).Error
	dc.NodePortMeshOnly = s.nodePortMeshOnly.Load()
	return &dc, err
}

// UpdateDatabaseConfigInput changes only what it carries: a nil field keeps
// what the database has.
type UpdateDatabaseConfigInput struct {
	// MeshExposed publishes the database's port on every node, or withdraws it.
	MeshExposed *bool
	// NodePort is the port to answer on. 0 asks the cluster to pick one.
	NodePort *int
}

// UpdateDatabaseConfig changes a database's network access and applies it to
// the cluster at once, so an operator who turns exposure on can connect without
// re-provisioning.
func (s *WorkloadService) UpdateDatabaseConfig(ctx context.Context, serviceID uuid.UUID, in UpdateDatabaseConfigInput) (*db.DatabaseConfig, error) {
	var dc db.DatabaseConfig
	if err := s.db.WithContext(ctx).Where("service_id = ?", serviceID).First(&dc).Error; err != nil {
		return nil, err
	}
	var svc db.Service
	if err := s.db.WithContext(ctx).Preload("Project").Preload("Ports").First(&svc, "id = ?", serviceID).Error; err != nil {
		return nil, err
	}

	exposed := dc.MeshExposed
	if in.MeshExposed != nil {
		exposed = *in.MeshExposed
	}
	want := dc.NodePort
	if in.NodePort != nil {
		want = *in.NodePort
	}
	if want != 0 && (want < nodePortMin || want > nodePortMax) {
		return nil, fmt.Errorf("a node port must be between %d and %d, or 0 to let the cluster choose", nodePortMin, nodePortMax)
	}
	if !exposed {
		want = 0
	}

	assigned, err := applyDatabaseMeshExposure(ctx, s.k8s, &dc, &svc, exposed, want)
	if err != nil {
		return nil, err
	}

	if err := s.db.WithContext(ctx).Model(&dc).Updates(map[string]any{
		"mesh_exposed": exposed,
		"node_port":    assigned,
	}).Error; err != nil {
		return nil, err
	}
	// A route to this database forwards to the port that just moved, so it has
	// to follow. Withdrawing mesh access leaves the route pointing at nothing,
	// which the console shows as failed rather than silently repairing: the
	// route is still something the operator asked for.
	if s.tcpRoutes != nil && assigned != 0 {
		s.tcpRoutes.Retarget(ctx, serviceID)
	}
	return s.GetDatabaseConfig(ctx, serviceID)
}

// The range Kubernetes assigns NodePorts from, and the only range it accepts a
// request in.
const (
	nodePortMin = 30000
	nodePortMax = 32767
)

// applyDatabaseMeshExposure creates, moves or removes the NodePort Service that
// makes a database reachable over the mesh, and returns the port the cluster
// ended up publishing (0 when it is not exposed).
//
// Kept next to the database's other cluster calls rather than inside either
// service, because both the config update and a re-provision have to do exactly
// this: a provision that skipped it would quietly withdraw a database an
// operator had exposed.
func applyDatabaseMeshExposure(ctx context.Context, k8s kubernetes.Interface, dc *db.DatabaseConfig, svc *db.Service, exposed bool, want int) (int, error) {
	if k8s == nil {
		return 0, nil
	}
	slug := dc.Slug
	if slug == "" {
		slug = slugify(svc.Name)
	}
	// The primary port, or the only one: the same choice the provision makes.
	var row *db.ServicePort
	for i := range svc.Ports {
		if svc.Ports[i].IsPrimary {
			row = &svc.Ports[i]
			break
		}
		if row == nil {
			row = &svc.Ports[i]
		}
	}
	if row == nil {
		return 0, fmt.Errorf("this database has no port to publish")
	}
	name := row.Name
	if name == "" {
		name = "db"
	}
	// The namespace may not exist yet: a database can be given mesh access
	// before it has ever been deployed - which is what a migration does, so
	// the port it was published on is ready the moment it moves.
	if err := appk8s.EnsureNamespace(ctx, k8s, svc.Project.Slug); err != nil {
		return 0, fmt.Errorf("publish %s on the mesh: %w", svc.Name, err)
	}
	assigned, err := appk8s.ApplyNodePortService(ctx, k8s, slug, svc.Project.Slug, []appk8s.PortSpec{{
		Name: name, Port: int32(row.Port), IsPublic: exposed, NodePort: int32(want),
	}})
	if err != nil {
		return 0, fmt.Errorf("publish %s on the mesh: %w", svc.Name, err)
	}
	return int(assigned[name]), nil
}

// k8sName returns the Deployment name backing a service.
//
// A database's Deployment carries a random suffix - "umami-db" is deployed as
// "umami-db-5e9871" - so its name cannot be derived from the service name. Any
// cluster call that assumes it can silently addresses a workload that does not
// exist: stopping a database reported success while it kept serving, deleting
// one left its Deployment, Service and PVC orphaned, and the status reconciler
// read the absence as failure and marked every database failed within thirty
// seconds of creation.
//
// The preloaded config is used when present, and looked up otherwise, so this
// is correct regardless of how the caller loaded the service.
func (s *WorkloadService) k8sName(ctx context.Context, svc *db.Service) string {
	return workloadName(ctx, s.db, svc)
}

// workloadName is the name a service's workload and its cluster Service carry,
// and so the hostname other workloads reach it by. Shared by everything that
// names it: what deploys it, and the variables it publishes about itself.
func workloadName(ctx context.Context, gdb *gorm.DB, svc *db.Service) string {
	if svc.Type != db.ServiceTypeDatabase {
		// Stored at creation. Empty on rows that predate the column, which fall
		// back to the name they were already deployed under - so nothing that
		// is running gets renamed and no backfill is needed.
		if svc.Slug != "" {
			return svc.Slug
		}
		return slugify(svc.Name)
	}
	if svc.DatabaseConfig != nil && svc.DatabaseConfig.Slug != "" {
		return svc.DatabaseConfig.Slug
	}
	var dc db.DatabaseConfig
	if err := gdb.WithContext(ctx).Where("service_id = ?", svc.ID).First(&dc).Error; err == nil && dc.Slug != "" {
		return dc.Slug
	}
	return slugify(svc.Name)
}

// GetK8sInfo returns the K8s namespace (= project slug) and deployment name
// (= app label) for a service, needed for pod listing and exec.
func (s *WorkloadService) GetK8sInfo(ctx context.Context, serviceID uuid.UUID) (namespace, k8sName string, err error) {
	var svc db.Service
	if err = s.db.WithContext(ctx).Preload("Project").First(&svc, "id = ?", serviceID).Error; err != nil {
		return
	}
	namespace = svc.Project.Slug
	if svc.Type == db.ServiceTypeDatabase {
		var dc db.DatabaseConfig
		if err = s.db.WithContext(ctx).Where("service_id = ?", serviceID).First(&dc).Error; err != nil {
			return
		}
		k8sName = dc.Slug
	} else {
		k8sName = appK8sName(&svc)
	}
	return
}

func (s *WorkloadService) Delete(ctx context.Context, serviceID uuid.UUID) error {
	// Remove the cluster workload before the row. Deleting only the record
	// leaves the Deployment and Service running under the same name, and a later
	// service with that name silently adopts the orphan - inheriting its image,
	// env and volume claims.
	//
	// A failure here is returned rather than ignored: dropping the row while the
	// workload keeps running is the bug this prevents, so the caller should see
	// that the cluster could not be cleaned up.
	if s.k8s != nil {
		var svc db.Service
		if err := s.db.WithContext(ctx).Preload("Project").First(&svc, "id = ?", serviceID).Error; err != nil {
			return err
		}
		if err := appk8s.DeleteWorkload(ctx, s.k8s, s.k8sName(ctx, &svc), svc.Project.Slug); err != nil {
			return fmt.Errorf("remove workload from the cluster: %w", err)
		}
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if len(serviceDeleteHooks) > 0 {
			var svc db.Service
			if err := tx.First(&svc, "id = ?", serviceID).Error; err != nil {
				return err
			}
			for _, h := range serviceDeleteHooks {
				if err := h(ctx, tx, &svc); err != nil {
					return err
				}
			}
		}
		if err := forgetResourceGrants(ctx, tx, db.ResourceService, serviceID); err != nil {
			return err
		}
		if err := forgetModelAPI(tx, serviceID); err != nil {
			return err
		}
		return tx.Delete(&db.Service{}, "id = ?", serviceID).Error
	})
}

// ─── Update ───────────────────────────────────────────────────────────────────

type UpdateWorkloadInput struct {
	Name          *string
	Image         *string
	UpdateNode    bool // when true, NodeID is applied (nil = auto-schedule)
	NodeID        *uuid.UUID
	Replicas      *int
	CPURequest    *string
	CPULimit      *string
	MemoryRequest *string
	MemoryLimit   *string
	EnvVars       *string      // nil = no change
	Ports         *[]PortInput // nil = no change; replaces all ports when set

	// UpdatePullRegistry controls whether PullRegistryIntegrationID is written.
	// When true, PullRegistryIntegrationID is applied (nil = clear / public image).
	UpdatePullRegistry        bool
	PullRegistryIntegrationID *uuid.UUID

	StartCommand *string // nil = no change; "" = the image's own

	// The ready check over HTTP; nil = no change. An empty ReadyPath turns it
	// off, and the rest with it.
	ReadyPath      *string
	ReadyPort      *int
	ReadyStartSecs *int
	LivePath       *string

	// The request limit; nil = no change. A MaxConcurrent of 0 turns it off,
	// and the rest with it.
	MaxConcurrent, MaxWaiting, MaxWaitSecs *int
}

// ErrBadReadyCheck wraps what is wrong with a ready check.
var ErrBadReadyCheck = errors.New("ready check")

// maxReadyStartSecs is the longest an app may take to load: an hour.
const maxReadyStartSecs = 3600

// readyCheckUpdates is what a change of the ready check writes, checked as the
// service will have it.
func readyCheckUpdates(svc db.Service, in UpdateWorkloadInput) (map[string]any, error) {
	if in.ReadyPath == nil && in.ReadyPort == nil && in.ReadyStartSecs == nil && in.LivePath == nil {
		return nil, nil
	}
	ready, port, secs, live := svc.ReadyPath, svc.ReadyPort, int(svc.ReadyStartSecs), svc.LivePath
	if in.ReadyPath != nil {
		ready = strings.TrimSpace(*in.ReadyPath)
	}
	if in.ReadyPort != nil {
		port = *in.ReadyPort
	}
	if in.ReadyStartSecs != nil {
		secs = *in.ReadyStartSecs
	}
	if in.LivePath != nil {
		live = strings.TrimSpace(*in.LivePath)
	}
	switch {
	case ready == "":
		if in.LivePath != nil && live != "" {
			return nil, fmt.Errorf("%w: a path to restart on needs a ready path too", ErrBadReadyCheck)
		}
		port, secs, live = 0, 0, ""
	case svc.Type != db.ServiceTypeApplication:
		return nil, fmt.Errorf("%w: only an app can have one", ErrBadReadyCheck)
	case port < 0 || port > 65535:
		return nil, fmt.Errorf("%w: %d is not a port", ErrBadReadyCheck, port)
	case secs < 0 || secs > maxReadyStartSecs:
		return nil, fmt.Errorf("%w: loading may take up to %d seconds", ErrBadReadyCheck, maxReadyStartSecs)
	}
	for _, p := range []string{ready, live} {
		if p != "" && (!strings.HasPrefix(p, "/") || len(p) > 500 || strings.ContainsFunc(p, func(r rune) bool { return r <= ' ' || r == 0x7f })) {
			return nil, fmt.Errorf("%w: %q is not a path, such as /ready", ErrBadReadyCheck, p)
		}
	}
	return map[string]any{"ready_path": ready, "ready_port": port, "ready_start_secs": secs, "live_path": live}, nil
}

// ErrBadRequestLimit wraps what is wrong with a request limit.
var ErrBadRequestLimit = errors.New("request limit")

const (
	maxRequestLimit    = 10000
	maxRequestWaitSecs = 300
	// defaultRequestWaitSecs is how long a request waits when the limit has a
	// line and does not say.
	defaultRequestWaitSecs = 30
)

// requestLimitUpdates is what a change of the request limit writes, checked as
// the service will have it.
func requestLimitUpdates(svc db.Service, in UpdateWorkloadInput) (map[string]any, error) {
	if in.MaxConcurrent == nil && in.MaxWaiting == nil && in.MaxWaitSecs == nil {
		return nil, nil
	}
	atOnce, waiting, secs := svc.MaxConcurrent, svc.MaxWaiting, svc.MaxWaitSecs
	for _, f := range []struct{ to, from *int }{{&atOnce, in.MaxConcurrent}, {&waiting, in.MaxWaiting}, {&secs, in.MaxWaitSecs}} {
		if f.from != nil {
			*f.to = *f.from
		}
	}
	switch {
	case atOnce == 0:
		waiting, secs = 0, 0
	case svc.Type != db.ServiceTypeApplication:
		return nil, fmt.Errorf("%w: only an app can have one", ErrBadRequestLimit)
	case atOnce < 0 || atOnce > maxRequestLimit || waiting < 0 || waiting > maxRequestLimit:
		return nil, fmt.Errorf("%w: give numbers up to %d", ErrBadRequestLimit, maxRequestLimit)
	case secs < 0 || secs > maxRequestWaitSecs:
		return nil, fmt.Errorf("%w: a request may wait up to %d seconds", ErrBadRequestLimit, maxRequestWaitSecs)
	case waiting == 0:
		secs = 0
	case secs == 0:
		secs = defaultRequestWaitSecs
	}
	return map[string]any{"max_concurrent": atOnce, "max_waiting": waiting, "max_wait_secs": secs}, nil
}

func (s *WorkloadService) Update(ctx context.Context, serviceID uuid.UUID, in UpdateWorkloadInput) (*db.Service, error) {
	// A rename changes the K8s object's name, and K8s names are immutable - the
	// old Deployment and Service cannot follow, they have to be replaced.
	//
	// Nothing did that before: the row was renamed and the cluster was left
	// alone, so the workload kept running under the old name owned by nothing,
	// and the next deploy created a second one under the new name. That is how a
	// deployment ends up running for months with no service behind it.
	//
	// Only applications are affected. A database's K8s name is its stored slug,
	// which is deliberately stable across renames.
	var before db.Service
	if err := s.db.WithContext(ctx).Preload("Project").First(&before, "id = ?", serviceID).Error; err != nil {
		return nil, err
	}
	// A rename moves the cluster workload only for a service with no stored
	// slug, whose Kubernetes name still derives from its display name. With a
	// slug, renaming changes what the console shows and nothing in the cluster.
	renamedFrom := ""
	if in.Name != nil && before.Type != db.ServiceTypeDatabase && before.Slug == "" {
		if old, want := slugify(before.Name), slugify(*in.Name); old != want {
			renamedFrom = old
		}
	}

	updates := map[string]any{}
	if in.Name != nil {
		updates["name"] = *in.Name
	}
	if in.Image != nil {
		updates["image"] = *in.Image
	}
	if in.UpdateNode {
		if err := schedulable(ctx, s.db, before.ProjectID, in.NodeID); err != nil {
			return nil, err
		}
		updates["node_id"] = in.NodeID // nil → NULL, uuid → pin
	}
	if in.Replicas != nil {
		updates["replicas"] = *in.Replicas
	}
	ready, err := readyCheckUpdates(before, in)
	if err != nil {
		return nil, err
	}
	maps.Copy(updates, ready)
	limit, err := requestLimitUpdates(before, in)
	if err != nil {
		return nil, err
	}
	maps.Copy(updates, limit)
	if in.StartCommand != nil {
		updates["start_command"] = strings.TrimSpace(*in.StartCommand)
	}
	if in.CPURequest != nil {
		updates["cpu_request"] = *in.CPURequest
	}
	if in.CPULimit != nil {
		updates["cpu_limit"] = *in.CPULimit
	}
	if in.MemoryRequest != nil {
		updates["memory_request"] = *in.MemoryRequest
	}
	if in.MemoryLimit != nil {
		updates["memory_limit"] = *in.MemoryLimit
	}
	if in.EnvVars != nil {
		updates["env_vars"] = db.EncryptedString(*in.EnvVars)
	}
	if in.UpdatePullRegistry {
		if err := registryScope.inOrg(ctx, s.db, before.Project.OrganizationID, in.PullRegistryIntegrationID, "registry integration"); err != nil {
			return nil, err
		}
		updates["pull_registry_integration_id"] = in.PullRegistryIntegrationID // nil → NULL, uuid → set
	}

	if in.Ports != nil {
		// Replace all ports in a transaction
		err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := tx.Where("service_id = ?", serviceID).Delete(&db.ServicePort{}).Error; err != nil {
				return err
			}
			hasPrimary := false
			for _, p := range *in.Ports {
				if p.IsPrimary {
					hasPrimary = true
				}
			}
			for i, p := range *in.Ports {
				primary := p.IsPrimary
				if !hasPrimary && i == 0 {
					primary = true
				}
				sp := db.ServicePort{
					ServiceID: serviceID,
					Name:      p.Name,
					Port:      p.Port,
					IsHTTP:    p.IsHTTP,
					IsPrimary: primary,
					IsPublic:  p.IsPublic,
				}
				if err := tx.Create(&sp).Error; err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}

	if len(updates) > 0 {
		if err := s.db.WithContext(ctx).Model(&db.Service{}).Where("id = ?", serviceID).Updates(updates).Error; err != nil {
			return nil, err
		}
	}
	if limit != nil {
		// The proxy applies it, from the routes it follows.
		if err := db.EdgeChanged(s.db.WithContext(ctx), db.EdgeRoutes); err != nil {
			return nil, err
		}
	}

	// A target-node change reaches the running workload now, not at the next
	// deploy, or the console would show a placement the cluster is not honouring.
	if in.UpdateNode {
		if err := s.applyNodePin(ctx, serviceID, in.NodeID); err != nil {
			return nil, err
		}
	}

	// Replace the workload under its new name: remove the old objects, then
	// re-apply from the freshly renamed row. Order matters - the old Deployment
	// goes first so the two never coexist, which is what produced a duplicate.
	//
	// Best-effort by design: the rename itself has already been committed, and
	// failing the whole call would leave the caller unsure which half applied.
	// The orphan report surfaces anything left behind.
	if renamedFrom != "" && s.k8s != nil && before.Project.Slug != "" {
		if err := appk8s.DeleteWorkload(ctx, s.k8s, renamedFrom, before.Project.Slug); err != nil {
			log.Printf("warning: rename %s: remove old workload: %v", renamedFrom, err)
		}
		if s.deployment != nil {
			if err := s.deployment.ReapplyService(ctx, serviceID); err != nil {
				log.Printf("warning: rename %s: re-apply under the new name: %v", renamedFrom, err)
			}
		}
	}
	return s.getByID(ctx, serviceID)
}

// applyNodePin pushes the service's target node onto its live Deployment.
//
// It refuses a move that the storage cannot follow: a service holding a bound
// node-local volume can only run where that volume lives, and pinning it
// elsewhere would leave the pod Pending forever with the reason buried in
// kubectl describe.
func (s *WorkloadService) applyNodePin(ctx context.Context, serviceID uuid.UUID, nodeID *uuid.UUID) error {
	if s.k8s == nil {
		return nil
	}
	var svc db.Service
	if err := s.db.WithContext(ctx).Preload("Project").First(&svc, "id = ?", serviceID).Error; err != nil {
		return err
	}

	nodeName := ""
	if nodeID != nil {
		var node db.Node
		if err := s.db.WithContext(ctx).First(&node, "id = ?", *nodeID).Error; err != nil {
			return fmt.Errorf("target node not found")
		}
		nodeName = node.Name
	}

	// Guard: bound volumes anchor the workload to their own node.
	var mounts []db.VolumeMount
	if err := s.db.WithContext(ctx).Preload("Volume").
		Where("service_id = ?", serviceID).Find(&mounts).Error; err == nil {
		for _, m := range mounts {
			if m.Volume.Slug == "" {
				continue
			}
			st, err := appk8s.GetVolumePVCStatus(ctx, s.k8s, m.Volume.Slug, svc.Project.Slug)
			if err != nil || !st.Bound || st.Node == "" {
				continue
			}
			if nodeName == "" {
				// Auto-schedule with a bound volume still resolves to the volume's
				// node; pin explicitly so the intent is visible in the cluster.
				nodeName = st.Node
				continue
			}
			if st.Node != nodeName {
				return fmt.Errorf(
					"volume %q is provisioned on %q — the service cannot run on %q; move it back or recreate the volume",
					m.Volume.Name, st.Node, nodeName)
			}
		}
	}

	return appk8s.SetDeploymentNode(ctx, s.k8s, s.k8sName(ctx, &svc), svc.Project.Slug, nodeName)
}

func (s *WorkloadService) GetEnvVars(ctx context.Context, serviceID uuid.UUID) (string, error) {
	var svc db.Service
	if err := s.db.WithContext(ctx).Select("env_vars").First(&svc, "id = ?", serviceID).Error; err != nil {
		return "", err
	}
	return string(svc.EnvVars), nil
}

// ─── Build config ─────────────────────────────────────────────────────────────

func (s *WorkloadService) GetBuildConfig(ctx context.Context, serviceID uuid.UUID) (*db.BuildConfig, error) {
	var bc db.BuildConfig
	if err := s.db.WithContext(ctx).Where("service_id = ?", serviceID).First(&bc).Error; err != nil {
		return nil, err
	}
	if s.deployment != nil {
		bc.ImagesKept = s.deployment.ImagesKept(ctx, serviceID)
	}
	if bc.GitRepo != "" {
		var gi *db.GitIntegration
		if bc.GitIntegrationID != nil {
			var row db.GitIntegration
			if s.db.WithContext(ctx).Select("provider", "base_url").Limit(1).Find(&row, "id = ?", bc.GitIntegrationID).RowsAffected == 1 {
				gi = &row
			}
		}
		bc.RepoURL = repoWebURL(gi, bc.GitRepo)
	}
	return &bc, nil
}

// KeepingEveryImage is a level's services made on their own that build and
// keep every image they build: made before a service kept its last images
// from the start. Services of a stack keep images as their stack says.
func (s *WorkloadService) KeepingEveryImage(ctx context.Context, projectID uuid.UUID) ([]db.Service, error) {
	var svcs []db.Service
	err := s.db.WithContext(ctx).
		Joins("JOIN build_configs ON build_configs.service_id = services.id").
		Where("services.project_id = ? AND services.stack_id IS NULL", projectID).
		Where("build_configs.builder <> ? AND NOT build_configs.rollback_enabled", db.BuilderImage).
		Order("services.name").Find(&svcs).Error
	return svcs, err
}

// KeepLastImages sets a level's services that keep every image to keep their
// last DefaultImageRetention, and removes the rest now. What it removes
// cannot be rolled back to afterwards.
func (s *WorkloadService) KeepLastImages(ctx context.Context, projectID uuid.UUID) ([]db.Service, error) {
	svcs, err := s.KeepingEveryImage(ctx, projectID)
	if err != nil {
		return nil, err
	}
	on, keep := true, db.DefaultImageRetention
	for _, svc := range svcs {
		if _, err := s.UpsertBuildConfig(ctx, svc.ID, UpdateBuildConfigInput{RollbackEnabled: &on, ImageRetention: &keep}); err != nil {
			return nil, err
		}
	}
	return svcs, nil
}

// GetBuildEnvVars returns the decrypted build-time env vars for a service.
func (s *WorkloadService) GetBuildEnvVars(ctx context.Context, serviceID uuid.UUID) (string, error) {
	bc, err := s.GetBuildConfig(ctx, serviceID)
	if err != nil {
		return "", err
	}
	return string(bc.BuildEnvVars), nil
}

// ErrBuildFolder is a build folder that is not a folder of the repository.
var ErrBuildFolder = errors.New(`the build folder must be a folder of the repository, such as "apps/web", or "." for its root`)

// BuildFolder is a service's build folder as it is kept: relative to the
// repository's root, without leading or trailing slashes, "." for the root.
// A folder outside the repository ("..") or that git would read as an
// option ("-") is refused.
func BuildFolder(s string) (string, error) {
	s = strings.Trim(strings.TrimSpace(s), "/")
	if s == "" || s == "." {
		return ".", nil
	}
	s = path.Clean(s)
	if strings.HasPrefix(s, "-") || strings.ContainsAny(s, "\\\x00\n") {
		return "", ErrBuildFolder
	}
	for _, part := range strings.Split(s, "/") {
		if part == ".." {
			return "", ErrBuildFolder
		}
	}
	return s, nil
}

type UpdateBuildConfigInput struct {
	GitIntegrationID      *uuid.UUID
	GitRepo               *string
	Branch                *string
	RootDir               *string // subdirectory within the repo to build from (e.g. "frontend")
	WorkspaceBuild        *bool   // build RootDir's app from the repository's root
	Builder               *db.BuilderType
	DockerfilePath        *string
	InstallCommand        *string // nil = no change; "" = the builder's own
	BuildCommand          *string // nil = no change; "" = the builder's own
	RegistryIntegrationID *uuid.UUID
	ClearRegistry         bool    // when true, set registry_integration_id to NULL
	BuildEnvVars          *string // nil = no change; "" = clear
	// BuildArgs are a Dockerfile build's arguments, as a compose file's
	// build.args names them; nil = no change.
	BuildArgs            *map[string]string
	BuilderNode          *string // nil = no change; "" = auto-schedule
	BuilderCPURequest    *string // nil = no change; "" = use default (250m)
	BuilderMemoryRequest *string // nil = no change; "" = use default (1Gi)
	BuilderCPULimit      *string // nil = no change; "" = no cap
	BuilderMemoryLimit   *string // nil = no change; "" = 4Gi, or the request when larger
	RollbackEnabled      *bool
	ImageRetention       *int
	AutoDeploy           *bool
	WatchPaths           *[]string
}

// UpsertBuildConfig creates or updates the BuildConfig for a service.
func (s *WorkloadService) UpsertBuildConfig(ctx context.Context, serviceID uuid.UUID, in UpdateBuildConfigInput) (*db.BuildConfig, error) {
	var bc db.BuildConfig
	err := s.db.WithContext(ctx).Where("service_id = ?", serviceID).First(&bc).Error
	isNew := errors.Is(err, gorm.ErrRecordNotFound)
	if err != nil && !isNew {
		return nil, err
	}
	if isNew {
		bc = db.BuildConfig{
			ServiceID:       serviceID,
			Builder:         db.BuilderRailpack,
			DockerfilePath:  "Dockerfile",
			RollbackEnabled: true,
			ImageRetention:  db.DefaultImageRetention,
		}
		// A stack's service keeps images as its stack says.
		var svc db.Service
		if s.db.WithContext(ctx).Select("stack_id").First(&svc, "id = ?", serviceID).Error == nil && svc.StackID != nil {
			var stack db.Stack
			if s.db.WithContext(ctx).Select("rollback_enabled", "image_retention").First(&stack, "id = ?", *svc.StackID).Error == nil {
				bc.RollbackEnabled, bc.ImageRetention = stack.RollbackEnabled, stack.ImageRetention
			}
		}
	}
	if in.GitIntegrationID != nil {
		bc.GitIntegrationID = in.GitIntegrationID
	}
	if in.GitRepo != nil {
		bc.GitRepo = *in.GitRepo
	}
	if in.Branch != nil {
		bc.Branch = *in.Branch
	}
	if in.RootDir != nil {
		dir, err := BuildFolder(*in.RootDir)
		if err != nil {
			return nil, err
		}
		bc.RootDir = dir
	}
	if in.WorkspaceBuild != nil {
		bc.WorkspaceBuild = *in.WorkspaceBuild
	}
	if bc.RootDir == "." || bc.RootDir == "" {
		bc.WorkspaceBuild = false // the root is built from the root anyway
	}
	if in.Builder != nil {
		bc.Builder = db.Builder(*in.Builder)
	}
	if in.DockerfilePath != nil {
		bc.DockerfilePath = *in.DockerfilePath
	}
	if in.InstallCommand != nil {
		bc.InstallCommand = strings.TrimSpace(*in.InstallCommand)
	}
	if in.BuildCommand != nil {
		bc.BuildCommand = strings.TrimSpace(*in.BuildCommand)
	}
	// Read once for what is checked against its project or organization.
	var svc db.Service
	if err := s.db.WithContext(ctx).Preload("Project").First(&svc, "id = ?", serviceID).Error; err != nil {
		return nil, err
	}
	if in.ClearRegistry {
		bc.RegistryIntegrationID = nil
	} else if in.RegistryIntegrationID != nil {
		if err := registryScope.inOrg(ctx, s.db, svc.Project.OrganizationID, in.RegistryIntegrationID, "registry integration"); err != nil {
			return nil, err
		}
		bc.RegistryIntegrationID = in.RegistryIntegrationID
	}
	if in.BuildEnvVars != nil {
		bc.BuildEnvVars = db.EncryptedString(*in.BuildEnvVars)
	}
	if in.BuildArgs != nil {
		bc.BuildArgs = db.EnvVarsMap(*in.BuildArgs)
	}
	if in.BuilderNode != nil {
		if err := builderPinnable(ctx, s.db, s.k8s, svc.ProjectID, *in.BuilderNode); err != nil {
			return nil, err
		}
		bc.BuilderNode = *in.BuilderNode
	}
	if in.BuilderCPURequest != nil {
		bc.BuilderCPURequest = *in.BuilderCPURequest
	}
	if in.BuilderMemoryRequest != nil {
		bc.BuilderMemoryRequest = *in.BuilderMemoryRequest
	}
	if in.BuilderCPULimit != nil {
		bc.BuilderCPULimit = *in.BuilderCPULimit
	}
	if in.BuilderMemoryLimit != nil {
		bc.BuilderMemoryLimit = *in.BuilderMemoryLimit
	}
	keptBefore := keptImages(bc)
	if in.RollbackEnabled != nil {
		bc.RollbackEnabled = *in.RollbackEnabled
	}
	if in.ImageRetention != nil {
		if *in.ImageRetention < 1 {
			return nil, fmt.Errorf("a service keeps at least 1 image")
		}
		bc.ImageRetention = *in.ImageRetention
	}
	if in.WatchPaths != nil {
		paths := make(db.StringArray, 0, len(*in.WatchPaths))
		for _, p := range *in.WatchPaths {
			if p = strings.Trim(strings.TrimSpace(p), "/"); p != "" {
				paths = append(paths, p)
			}
		}
		bc.WatchPaths = paths
	}
	if in.AutoDeploy != nil {
		bc.AutoDeploy = *in.AutoDeploy
	} else if isNew {
		// On by default for a service built from a connected repository: that
		// is what someone connecting a repository is asking for, and leaving it
		// off meant every new service silently ignored its pushes until
		// somebody found this switch.
		//
		// Not for a repository with no connection: nothing can report a push
		// there, so it would promise something it cannot do. Those use the
		// deploy URL instead.
		bc.AutoDeploy = bc.GitIntegrationID != nil
	}
	if err := validateBuilderResources(bc.BuilderCPURequest, bc.BuilderCPULimit, bc.BuilderMemoryRequest, bc.BuilderMemoryLimit); err != nil {
		return nil, err
	}
	if isNew {
		// Generate a per-service deploy token so the user can set up a manual webhook
		// without needing a GitHub App integration.
		// tokenErr, not err: `deployToken, err :=` declared a second err inside
		// this block, so the create's result went into that one and the outer
		// err kept the ErrRecordNotFound from the lookup above - which this
		// function then returned for every build configuration it created.
		deployToken, tokenErr := generateDeployToken()
		if tokenErr != nil {
			return nil, tokenErr
		}
		bc.DeployToken = db.EncryptedString(deployToken)
		err = s.db.WithContext(ctx).Create(&bc).Error
	} else {
		err = s.db.WithContext(ctx).Save(&bc).Error
	}
	if err == nil && !bc.AutoDeploy && bc.GitIntegrationID != nil && s.git != nil {
		// Turned off: take the hook away, unless another service built from the
		// same repository still deploys on its pushes.
		s.git.removePushHookQuietly(*bc.GitIntegrationID, bc.GitRepo)
	}
	if err == nil && bc.AutoDeploy && bc.GitIntegrationID != nil && s.git != nil {
		// GitHub's App already delivers every push; the other providers hold a
		// hook per repository, and this is where the first service on that
		// repository asks for one. It cannot fail the save: a token without the
		// scope to manage hooks is common, and the console then shows the URL
		// and secret to add by hand.
		s.git.ensurePushHookQuietly(*bc.GitIntegrationID, bc.GitRepo)
	}
	if err == nil && !isNew && s.deployment != nil && keptImages(bc) < keptBefore {
		// A tighter limit is expected to free its images now, not at the
		// service's next build, which may be weeks away.
		s.deployment.PruneImages(ctx, serviceID)
	}
	return &bc, err
}

// keptImages is how many images a build config keeps: every one, when it
// does not limit them.
func keptImages(bc db.BuildConfig) int {
	if !bc.RollbackEnabled || bc.ImageRetention <= 0 {
		return math.MaxInt
	}
	return bc.ImageRetention
}

// RegenerateDeployToken creates a new deploy token for the build config of the
// given service, replacing any existing token.
func (s *WorkloadService) RegenerateDeployToken(ctx context.Context, serviceID uuid.UUID) (string, error) {
	var bc db.BuildConfig
	if err := s.db.WithContext(ctx).Where("service_id = ?", serviceID).First(&bc).Error; err != nil {
		return "", err
	}
	token, err := generateDeployToken()
	if err != nil {
		return "", err
	}
	if err := s.db.WithContext(ctx).Model(&bc).Update("deploy_token", db.EncryptedString(token)).Error; err != nil {
		return "", err
	}
	return token, nil
}

// generateDeployToken returns a cryptographically random 32-byte hex string
// used as a per-service webhook deploy token.
func generateDeployToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate deploy token: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// toPortSpecs converts loaded ServicePort rows into k8s PortSpec values,
// preserving any already-assigned NodePorts so they survive re-deployments.
func toPortSpecs(ports []db.ServicePort) []appk8s.PortSpec {
	specs := make([]appk8s.PortSpec, len(ports))
	for i, p := range ports {
		specs[i] = appk8s.PortSpec{
			Name:     p.Name,
			Port:     int32(p.Port),
			IsPublic: p.IsPublic,
			NodePort: int32(p.NodePort),
		}
	}
	return specs
}

// primaryPort returns the container port of the primary ServicePort, or 3000.
func primaryPort(ports []db.ServicePort) int32 {
	for _, p := range ports {
		if p.IsPrimary {
			return int32(p.Port)
		}
	}
	if len(ports) > 0 {
		return int32(ports[0].Port)
	}
	return 3000
}
