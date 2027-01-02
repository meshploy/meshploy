package service

import (
	"bufio"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/meshploy/packages/hostagent"
	"io"
	"log"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	db "github.com/meshploy/packages/db"
	"github.com/meshploy/packages/server/config"
	appk8s "github.com/meshploy/packages/server/k8s"
	"gorm.io/gorm"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes"
)

// ErrK8sNotConfigured is returned when an operation needs a cluster and this
// instance has none - the documented local-dev state, where mesh and cluster
// features are no-ops. It is an instance-level condition, not a per-resource
// failure: a caller that fans out over many resources should check it once and
// skip, rather than reporting the same sentence once per resource.
var ErrK8sNotConfigured = errors.New("kubernetes is not configured on this instance")

// K8sConfigured reports whether this instance has a cluster to deploy to.
// Callers that roll out many services use it to skip the rollout entirely
// rather than failing each one with the same instance-level reason.
func (s *DeploymentService) K8sConfigured() bool { return s != nil && s.k8s != nil }

type DeploymentService struct {
	// host is the host agent's folder when it is not the one cfg names on
	// this machine: the cluster agent's.
	host hostagent.Folder

	// configFiles supplies a service's projected files. Assigned after
	// construction in service.New; the two services reference each other.
	configFiles *ConfigFileService
	// models puts a service's models on the machine it runs on. Assigned in
	// service.New.
	models *ModelService
	// placement says whether there is memory for it. Assigned after
	// construction.
	placement *PlacementService

	db        *gorm.DB
	cfg       *config.Config
	k8s       kubernetes.Interface // nil when K8s is not configured
	cluster   appk8s.Driver        // starts builds; nil exactly when k8s is
	git       *GitIntegrationService
	varGroups *VariableGroupService
	notif     *NotificationService
	// routes publishes the routes waiting for a service's first deploy in an
	// environment level. Assigned in service.New.
	routes *RouteService
	// tcpRoutes follows a deploy with the TCP routes a service's ports ask
	// for by being published on one address. Assigned in service.New.
	tcpRoutes *TCPRouteService
	// registry is the built-in registry as a pool's projects may use it; nil
	// outside a pool.
	registry *poolRegistry
	// sandbox picks the runtime a service's pods take.
	sandbox *SandboxService
	// nodes reads a node's metrics, for a build's image download. Assigned
	// in service.New.
	nodes *NodeService
	// k3s holds a deploy until the cluster's upgrade is over: a push that
	// arrives meanwhile is not sent again. Assigned in service.New.
	k3s *K3sHold
	// awaiting is the deployments this process holds back until then.
	awaiting sync.Map
	// replacedBy is, by deployment, the one that took its place after an
	// upgrade of k3s.
	replacedBy sync.Map
	// pulls is each build job's image download under way (*pullWatch), by
	// job name.
	pulls sync.Map
	// jobs rewrites a job's schedule in the cluster, whose variables are read
	// when it is written. Assigned in service.New.
	jobs *JobService
	// execInDatabase stands in for running a script in a database's
	// container, in tests. Nil runs it there.
	execInDatabase func(ctx context.Context, namespace, container, script string) error
}

// ─── Read ─────────────────────────────────────────────────────────────────────

func (s *DeploymentService) List(ctx context.Context, serviceID uuid.UUID) ([]db.Deployment, error) {
	deployments := make([]db.Deployment, 0)
	err := s.db.WithContext(ctx).
		Where("service_id = ?", serviceID).
		Order("created_at DESC").
		Find(&deployments).Error
	return deployments, err
}

func (s *DeploymentService) Get(ctx context.Context, deploymentID, serviceID uuid.UUID) (*db.Deployment, error) {
	var d db.Deployment
	err := s.db.WithContext(ctx).First(&d, "id = ? AND service_id = ?", deploymentID, serviceID).Error
	return &d, err
}

func (s *DeploymentService) getByID(ctx context.Context, deploymentID uuid.UUID) (*db.Deployment, error) {
	var d db.Deployment
	err := s.db.WithContext(ctx).First(&d, "id = ?", deploymentID).Error
	return &d, err
}

// ─── Trigger ──────────────────────────────────────────────────────────────────

// TriggerInput carries everything the caller must supply.
type TriggerInput struct {
	ServiceID uuid.UUID
	// TriggeredBy is the user ID (stored in deployment log).
	TriggeredBy uuid.UUID
	// Commit builds this commit of the service's branch rather than its
	// newest: a stack's rollout passes what its last sync read, so an apply
	// builds what that sync saw. Empty builds the branch as it is now.
	Commit string
}

// Trigger creates a Deployment record, then fires off the build+deploy pipeline
// in a background goroutine. Returns the pending Deployment immediately.
//
// Returns an error if K8s is not configured or the service is missing a
// BuildConfig. The goroutine handles all subsequent status updates.
func (s *DeploymentService) Trigger(ctx context.Context, in TriggerInput) (*db.Deployment, error) {
	if s.k8s == nil {
		return nil, fmt.Errorf("%w (set KUBECONFIG)", ErrK8sNotConfigured)
	}

	// Load the service + its project (for namespace) + build config.
	var svc db.Service
	if err := s.db.WithContext(ctx).
		Preload("Project").
		Preload("Ports").
		First(&svc, "id = ?", in.ServiceID).Error; err != nil {
		return nil, fmt.Errorf("service not found: %w", err)
	}
	if err := checkProjectHold(ctx, s.db, svc.ProjectID); err != nil {
		return nil, err
	}

	if svc.Type == db.ServiceTypeDatabase {
		return s.provisionDatabase(ctx, &svc)
	}
	if svc.Type != db.ServiceTypeApplication {
		return nil, fmt.Errorf("only application services can be deployed via build pipeline")
	}
	// Refused before anything runs: deploying would start it without variables
	// it needs, or with a lower level's.
	if err := s.checkBorrowing(ctx, svc.ID); err != nil {
		return nil, err
	}

	// Try to load the build config. Services with a pre-built image have no build config.
	var bc db.BuildConfig
	hasBc := s.db.WithContext(ctx).
		Where("service_id = ?", in.ServiceID).
		Preload("RegistryIntegration").
		First(&bc).Error == nil

	if !hasBc || (bc.GitRepo == "" && !bc.BuildsFromUpload()) {
		// No source to build - deploy the pre-configured image directly (no build step).
		if svc.Image == "" {
			return nil, fmt.Errorf("no image configured and no git source — set an image or configure a git source")
		}
		return s.triggerDirectDeploy(ctx, &svc, in.TriggeredBy)
	}

	// Resolve registry credentials.
	registryHost, registryUser, registryPass, err := s.resolveRegistry(ctx, &bc)
	if err != nil {
		return nil, fmt.Errorf("registry: %w", err)
	}

	// Derive image name: registry/project-service:deploymentid[:8]
	deploymentID := uuid.New()
	tag := deploymentID.String()[:8]
	imageName := fmt.Sprintf("%s/%s-%s:%s",
		strings.TrimSuffix(registryHost, "/"),
		svc.Project.Slug,
		appK8sName(&svc),
		tag,
	)

	// Job name: build-{service-slug}-{tag}
	jobName := fmt.Sprintf("build-%s-%s", appK8sName(&svc), tag)
	namespace := svc.Project.Slug

	deployment := db.Deployment{
		Base:      db.Base{ID: deploymentID},
		ServiceID: in.ServiceID,
		// Queued until a node takes the build pod; runPipeline moves it on.
		Status:       db.DeploymentPending,
		Image:        imageName,
		BuildJobName: jobName,
		Source:       db.DeploySourceBuild,
		SourceBranch: bc.Branch,
		Log:          fmt.Sprintf("Build triggered by user %s\n", in.TriggeredBy),
	}
	if bc.BuildsFromUpload() {
		// An uploaded folder has no branch; its commit line is the builder's.
		deployment.SourceBranch = ""
	} else if in.Commit != "" {
		// Known before the build, which confirms it in its log.
		deployment.SourceCommit = shortCommit(in.Commit)
		deployment.Log += fmt.Sprintf("Building commit %s of %s, as the stack's last sync read it\n", shortCommit(in.Commit), bc.Branch)
	}
	if err := s.db.WithContext(ctx).Create(&deployment).Error; err != nil {
		return nil, fmt.Errorf("create deployment record: %w", err)
	}

	// Resolve how the builder clones. A public repo has no integration and is
	// cloned anonymously; an uploaded folder is not cloned at all.
	var gitIntegration *db.GitIntegration
	if bc.GitIntegrationID != nil && !bc.BuildsFromUpload() {
		var gi db.GitIntegration
		if err := s.db.WithContext(ctx).First(&gi, "id = ?", bc.GitIntegrationID).Error; err != nil {
			s.failDeployment(deployment.ID, "git integration not found; it may have been deleted")
			return &deployment, nil
		}
		gitIntegration = &gi
	}
	var gitCreds gitCredentials
	if !bc.BuildsFromUpload() {
		gitCreds, err = s.git.cloneCredentials(ctx, gitIntegration, bc.GitRepo)
		if err != nil {
			s.failDeployment(deployment.ID, err.Error())
			return &deployment, nil
		}
	}

	// Same as the direct path: the service is deploying until the pipeline says
	// otherwise, and a build makes that window minutes long, not seconds.
	s.db.WithContext(ctx).Model(&db.Service{}).Where("id = ?", svc.ID).
		Update("status", db.ServiceDeploying)

	// Launch the pipeline in the background.
	go s.runPipeline(context.Background(), runPipelineArgs{
		deployment:   deployment,
		svc:          svc,
		bc:           bc,
		namespace:    namespace,
		jobName:      jobName,
		imageName:    imageName,
		git:          gitCreds,
		commit:       in.Commit,
		registryHost: registryHost,
		registryUser: registryUser,
		registryPass: registryPass,
	})

	return &deployment, nil
}

// triggerDirectDeploy deploys a service that already has a pre-configured image
// (no build step). Handles both public images and private images with a
// PullRegistryIntegrationID set.
func (s *DeploymentService) triggerDirectDeploy(ctx context.Context, svc *db.Service, triggeredBy uuid.UUID) (*db.Deployment, error) {
	if s.k8s == nil {
		return nil, fmt.Errorf("%w (set KUBECONFIG)", ErrK8sNotConfigured)
	}
	deploymentID := uuid.New()
	deployment := db.Deployment{
		Base:      db.Base{ID: deploymentID},
		ServiceID: svc.ID,
		Status:    db.DeploymentDeploying,
		Image:     svc.Image,
		Source:    db.DeploySourceImage,
		Log:       fmt.Sprintf("Direct image deploy triggered by user %s\n", triggeredBy),
	}
	if err := s.db.WithContext(ctx).Create(&deployment).Error; err != nil {
		return nil, fmt.Errorf("create deployment record: %w", err)
	}
	// Mark the service as deploying for the duration.
	//
	// Nothing set this before, so a service kept whatever status it had while a
	// deploy ran - "stopped" for a freshly created one - and its stack rolled
	// that up as idle. The UI showed a deployment in progress beside a service
	// claiming to be stopped, inside a stack claiming to be idle.
	s.db.WithContext(ctx).Model(&db.Service{}).Where("id = ?", svc.ID).
		Update("status", db.ServiceDeploying)

	go func() {
		bgCtx := context.Background()
		if !s.awaitK3s(bgCtx, deployment) {
			return
		}
		namespace := svc.Project.Slug

		if err := appk8s.EnsureNamespace(bgCtx, s.k8s, namespace); err != nil {
			s.failDeployment(deploymentID, "failed to ensure namespace: "+err.Error())
			return
		}

		// Resolve imagePullSecret for private images.
		pullSecretName := ""
		if svc.PullRegistryIntegrationID != nil {
			var reg db.RegistryIntegration
			if err := s.db.WithContext(bgCtx).First(&reg, svc.PullRegistryIntegrationID).Error; err != nil {
				s.failDeployment(deploymentID, "pull registry integration not found")
				return
			}
			pullSecretName = "meshploy-pull-" + svc.PullRegistryIntegrationID.String()[:8]
			if err := appk8s.EnsureRegistryPullSecret(bgCtx, s.k8s, namespace, pullSecretName, reg.Endpoint, string(reg.Username), string(reg.Password)); err != nil {
				s.failDeployment(deploymentID, "failed to create pull secret: "+err.Error())
				return
			}
		}

		var svcPorts []db.ServicePort
		s.db.WithContext(bgCtx).Where("service_id = ?", svc.ID).Find(&svcPorts)
		portSpecs := toPortSpecs(svcPorts)
		port := primaryPort(svcPorts)

		nodeName := ""
		if svc.NodeID != nil {
			var node db.Node
			if s.db.WithContext(bgCtx).First(&node, svc.NodeID).Error == nil {
				nodeName = node.Name
			}
		}

		envVars := s.serviceEnv(bgCtx, svc, port, deploymentID)
		volMounts := resolveServiceVolumeMounts(bgCtx, s.db, svc.ID)

		probes := probesOf(svc)
		wp := appk8s.WorkloadParams{
			LivenessProbe:       probes.live,
			ReadinessProbe:      probes.ready,
			StartupProbe:        probes.startup,
			StartSecs:           probes.startSecs,
			ConfigFiles:         s.configMountsFor(bgCtx, svc.ID, appK8sName(svc), namespace),
			Name:                appK8sName(svc),
			Namespace:           namespace,
			Image:               svc.Image,
			Ports:               portSpecs,
			Replicas:            int32(svc.Replicas),
			Env:                 envVars,
			CPURequest:          svc.CPURequest,
			CPULimit:            svc.CPULimit,
			MemoryRequest:       svc.MemoryRequest,
			MemoryLimit:         svc.MemoryLimit,
			NodeName:            nodeName,
			VolumeMounts:        volMounts,
			ImagePullSecretName: pullSecretName,
			Command:             containerCommand(svc.StartCommand, svc.Command),
			Args:                containerArgs(svc.StartCommand, svc.Args),
		}
		depLog := deployment.Log
		if err := s.startWorkload(bgCtx, svc, wp, deploymentID, func(line string) { s.appendLog(deploymentID, &depLog, line) }); err != nil {
			s.workloadNotStarted(deploymentID, depLog, "failed to apply K8s deployment: ", err)
			return
		}
		s.markDeployed(bgCtx, svc, wp.Image)
		if err := s.applyInClusterService(bgCtx, svc, namespace, portSpecs); err != nil {
			s.failDeployment(deploymentID, "failed to apply K8s service: "+err.Error())
			return
		}
		assignedNPs, err := appk8s.ApplyNodePortService(bgCtx, s.k8s, appK8sName(svc), namespace, portSpecs)
		if err != nil {
			s.failDeployment(deploymentID, "failed to apply K8s NodePort service: "+err.Error())
			return
		}
		for _, sp := range svcPorts {
			if np, ok := assignedNPs[sp.Name]; ok && np != 0 {
				s.db.Model(&db.ServicePort{}).Where("id = ?", sp.ID).Update("node_port", np)
			}
		}

		// Applying the manifest only means the API server accepted it. Follow the
		// rollout to its actual outcome, streaming what the cluster does on the
		// way, so a service that never starts is reported as failed rather than
		// as "Deployment applied successfully".
		depLog += "Deployment applied. Waiting for the rollout…\n"
		s.appendLog(deploymentID, &depLog, "")
		res := s.awaitWorkload(bgCtx, svc, namespace,
			func(line string) { s.appendLog(deploymentID, &depLog, line) })

		if !res.Succeeded {
			s.failDeployment(deploymentID, depLog+"\nRollout failed: "+res.Reason)
			s.db.Model(&db.Service{}).Where("id = ?", svc.ID).Updates(map[string]any{
				"status": db.ServiceFailed,
			})
			return
		}

		s.succeedDeployment(bgCtx, deploymentID, svc.ID, depLog, "")

		if s.varGroups != nil {
			var freshSvc db.Service
			if err := s.db.WithContext(bgCtx).Preload("Ports").First(&freshSvc, "id = ?", svc.ID).Error; err == nil {
				_ = s.varGroups.UpsertSystemGroup(bgCtx, &freshSvc, namespace)
			}
		}
	}()

	return &deployment, nil
}

// ─── Pipeline goroutine ───────────────────────────────────────────────────────

type runPipelineArgs struct {
	deployment   db.Deployment
	svc          db.Service
	bc           db.BuildConfig
	namespace    string
	jobName      string
	imageName    string
	git          gitCredentials
	commit       string // "" = the branch's newest
	registryHost string
	registryUser string
	registryPass string
}

// shortCommit is a commit hash as deployments show it.
func shortCommit(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

// uploadedSource is where the build fetches an uploaded folder from; nil for
// a build that clones.
func (a runPipelineArgs) uploadedSource() *appk8s.UploadedSource {
	if !a.bc.BuildsFromUpload() {
		return nil
	}
	return &appk8s.UploadedSource{
		URL:    uploadBlobURL(a.registryHost, a.bc.UploadRepo, a.bc.UploadDigest),
		Digest: a.bc.UploadDigest,
		Name:   a.bc.UploadName,
	}
}

// waitsForK3s ends the log of a deployment for as long as an upgrade of k3s
// holds it back: nothing of it has started, which an API that restarts reads there.
const waitsForK3s = "Waiting for the upgrade of k3s to end.\n"

// awaitK3s holds d back while k3s is upgraded. It answers false when d must not
// go on, a newer one having waited too.
func (s *DeploymentService) awaitK3s(ctx context.Context, d db.Deployment) bool {
	if !s.k3s.Held() {
		return true
	}
	s.awaiting.Store(d.ID, true)
	defer s.awaiting.Delete(d.ID)
	s.setStatus(d.ID, d.Status, d.Log+waitsForK3s)
	s.k3s.Wait(ctx)
	if s.dropIfReplaced(ctx, d) {
		return false
	}
	s.setStatus(d.ID, d.Status, d.Log)
	return true
}

// dropIfReplaced ends d when a newer deployment of its service waited for the upgrade
// of k3s with it: started together, the older one could end last and win.
func (s *DeploymentService) dropIfReplaced(ctx context.Context, d db.Deployment) bool {
	var newer []db.Deployment
	if err := s.db.WithContext(ctx).
		Where("service_id = ? AND id <> ? AND created_at >= ? AND status <> ?", d.ServiceID, d.ID, d.CreatedAt, db.DeploymentFailed).
		Order("created_at DESC").Limit(1).Find(&newer).Error; err != nil || len(newer) == 0 {
		return false
	}
	s.followInstead(ctx, d.ID, newer[0].ID)
	s.setStatus(d.ID, db.DeploymentFailed, d.Log+"Not deployed: a newer deployment waited for the upgrade of k3s too, and replaces it.\n")
	return true
}

func (s *DeploymentService) runPipeline(ctx context.Context, a runPipelineArgs) {
	if !s.awaitK3s(ctx, a.deployment) {
		return
	}
	// BUILDER_IMAGE overrides; otherwise the builder matching this API's
	// channel. It is passed to the job below.
	builderImage := s.cfg.BuilderImage
	if builderImage == "" {
		builderImage = appk8s.DefaultBuilderImage()
	}

	// Ensure the project namespace exists.
	if err := appk8s.EnsureNamespace(ctx, s.k8s, a.namespace); err != nil {
		s.failDeployment(a.deployment.ID, "failed to ensure namespace: "+err.Error())
		return
	}

	// Ensure the per-namespace build cache PVC exists (created once, reused
	// across all builds so nix/npm layers are not re-downloaded every time).
	if err := appk8s.EnsureBuildCachePVC(ctx, s.k8s, a.namespace, a.bc.BuilderNode); err != nil {
		s.failDeployment(a.deployment.ID, "failed to ensure build cache PVC: "+err.Error())
		return
	}

	// Fail now, with directions, when no node can take the build; the job
	// would otherwise sit Pending until the build timeout.
	if problem := s.buildNodeProblem(ctx, a.bc.BuilderNode); problem != "" {
		s.failDeployment(a.deployment.ID, problem)
		return
	}

	// Create the build Job.
	params := appk8s.BuildJobParams{
		JobName:        a.jobName,
		Namespace:      a.namespace,
		Image:          builderImage,
		GitRepo:        a.bc.GitRepo,
		GitURL:         a.git.URL,
		GitUser:        a.git.User,
		GitBranch:      a.bc.Branch,
		GitCommit:      a.commit,
		GitToken:       a.git.Token,
		RootDir:        a.bc.BuildContext(),
		DockerfilePath: a.bc.DockerfilePath,
		Builder:        string(db.Builder(a.bc.Builder)),
		ImageDest:      a.imageName,
		RegistryHost:   a.registryHost,
		RegistryUser:   a.registryUser,
		RegistryPass:   a.registryPass,
		BuildEnvVars:   s.buildEnv(ctx, a),
		CacheLimitMB:   s.cfg.BuildCacheLimitGB * 1024,
		InstallCommand: a.bc.InstallCommand,
		BuildCommand:   a.bc.BuildCommand,
		ServiceStarts:  strings.TrimSpace(a.svc.StartCommand) != "" || len(a.svc.Command) > 0,
		BuilderNode:    a.bc.BuilderNode,
		CPURequest:     a.bc.BuilderCPURequest,
		MemoryRequest:  a.bc.BuilderMemoryRequest,
		CPULimit:       a.bc.BuilderCPULimit,
		MemoryLimit:    a.bc.BuilderMemoryLimit,
		Source:         a.uploadedSource(),
	}
	s.registry.forBuild(&params, a.bc.UploadRepo)
	err := s.cluster.StartBuild(ctx, params)
	if err != nil {
		s.failDeployment(a.deployment.ID, "failed to create build job: "+err.Error())
		return
	}

	// Queued until a node takes the pod; only then is it building.
	s.setStatus(a.deployment.ID, db.DeploymentPending, "Build job created: "+a.jobName+"\nWaiting for a build node…")
	s.followBuild(ctx, a)
}

// followBuild waits for a deployment's build job, then deploys what it built.
// It is the part of a pipeline an API restart can pick up again: the job goes
// on in the cluster whatever happens to the process that started it.
func (s *DeploymentService) followBuild(ctx context.Context, a runPipelineArgs) {
	pull := s.followPull(ctx, a.namespace, a.jobName)
	defer pull.stop()
	// Wait for the job to finish, as long as a build may run.
	result := appk8s.WaitForJobWith(ctx, s.k8s, a.namespace, a.jobName, appk8s.JobWaitOptions{
		Timeout:       appk8s.BuildDeadline,
		Unschedulable: buildUnschedulableGrace,
		OnStarted: func(node string) {
			s.setStatus(a.deployment.ID, db.DeploymentBuilding, "Build job created: "+a.jobName+"\nBuilding on node "+node)
		},
	})

	// What the build found out about the app, for the service's hints: kept
	// whether or not the build worked, since a failed one often says most.
	s.recordStack(ctx, a.deployment.ID, result.Log)

	if result.Unschedulable {
		// Deleted so it cannot start later, after the deploy was reported failed.
		fg := metav1.DeletePropagationForeground
		_ = s.k8s.BatchV1().Jobs(a.namespace).Delete(context.Background(), a.jobName, metav1.DeleteOptions{PropagationPolicy: &fg})
		s.failDeployment(a.deployment.ID, noBuildNodeMessage(result.Log))
		return
	}
	if !result.Success {
		msg := result.Log
		if result.OutOfMemory {
			msg += "\n\n" + buildOutOfMemoryMessage(a.bc.BuilderMemoryRequest, a.bc.BuilderMemoryLimit)
		}
		if w := pull.stillPulling(); w != nil {
			msg += "\n\n" + slowPullMessage(w)
		}
		s.failDeployment(a.deployment.ID, msg)
		return
	}

	s.setStatus(a.deployment.ID, db.DeploymentDeploying, result.Log)

	// Load ports fresh (may differ from snapshot in runPipelineArgs).
	var svcPorts []db.ServicePort
	s.db.WithContext(ctx).Where("service_id = ?", a.svc.ID).Find(&svcPorts)
	portSpecs := toPortSpecs(svcPorts)
	port := primaryPort(svcPorts)

	// Resolve node name if a specific node is pinned.
	nodeName := ""
	if a.svc.NodeID != nil {
		var node db.Node
		if err := s.db.WithContext(ctx).First(&node, a.svc.NodeID).Error; err == nil {
			nodeName = node.Name
		}
	}

	envVars := s.serviceEnv(ctx, &a.svc, port, a.deployment.ID)

	// Ensure imagePullSecret when the built image is in a private registry.
	pullSecretName := ""
	if a.registryHost != "" && a.registryUser != "" {
		pullSecretName = "meshploy-reg-" + appK8sName(&a.svc)
		if err := appk8s.EnsureRegistryPullSecret(ctx, s.k8s, a.namespace, pullSecretName, a.registryHost, a.registryUser, a.registryPass); err != nil {
			s.failDeployment(a.deployment.ID, "failed to create pull secret: "+err.Error())
			return
		}
	}

	// Apply K8s Deployment + Service.
	volMounts := resolveServiceVolumeMounts(ctx, s.db, a.svc.ID)
	probes := probesOf(&a.svc)
	wp := appk8s.WorkloadParams{
		LivenessProbe:       probes.live,
		ReadinessProbe:      probes.ready,
		StartupProbe:        probes.startup,
		StartSecs:           probes.startSecs,
		ConfigFiles:         s.configMountsFor(ctx, a.svc.ID, appK8sName(&a.svc), a.namespace),
		Name:                appK8sName(&a.svc),
		Namespace:           a.namespace,
		Image:               a.imageName,
		Ports:               portSpecs,
		Replicas:            int32(a.svc.Replicas),
		Env:                 envVars,
		CPURequest:          a.svc.CPURequest,
		CPULimit:            a.svc.CPULimit,
		MemoryRequest:       a.svc.MemoryRequest,
		MemoryLimit:         a.svc.MemoryLimit,
		NodeName:            nodeName,
		VolumeMounts:        volMounts,
		ImagePullSecretName: pullSecretName,
		Command:             containerCommand(a.svc.StartCommand, a.svc.Command),
		Args:                containerArgs(a.svc.StartCommand, a.svc.Args),
	}
	depLog := result.Log + "\n"
	if err := s.startWorkload(ctx, &a.svc, wp, a.deployment.ID, func(line string) { s.appendLog(a.deployment.ID, &depLog, line) }); err != nil {
		s.workloadNotStarted(a.deployment.ID, depLog, "failed to apply K8s deployment: ", err)
		return
	}
	s.markDeployed(ctx, &a.svc, wp.Image)
	if err := s.applyInClusterService(ctx, &a.svc, a.namespace, portSpecs); err != nil {
		s.failDeployment(a.deployment.ID, "failed to apply K8s service: "+err.Error())
		return
	}
	assignedNPs, err := appk8s.ApplyNodePortService(ctx, s.k8s, appK8sName(&a.svc), a.namespace, portSpecs)
	if err != nil {
		s.failDeployment(a.deployment.ID, "failed to apply K8s NodePort service: "+err.Error())
		return
	}

	// Persist assigned NodePorts back to service_ports rows.
	for _, sp := range svcPorts {
		if np, ok := assignedNPs[sp.Name]; ok && np != 0 {
			s.db.Model(&db.ServicePort{}).Where("id = ?", sp.ID).Update("node_port", np)
		}
	}

	// Follow the rollout rather than reporting the apply as the outcome - see
	// the note on WatchRollout. A built image that starts and immediately exits
	// is a failed deploy, not a successful one.
	depLog += "Deployment applied. Waiting for the rollout…\n"
	s.appendLog(a.deployment.ID, &depLog, "")
	res := s.awaitWorkload(ctx, &a.svc, a.namespace,
		func(line string) { s.appendLog(a.deployment.ID, &depLog, line) })

	if !res.Succeeded {
		s.failDeployment(a.deployment.ID, depLog+"\nRollout failed: "+res.Reason)
		s.db.Model(&db.Service{}).Where("id = ?", a.svc.ID).Updates(map[string]any{
			"image":  a.imageName,
			"status": db.ServiceFailed,
		})
		return
	}

	s.succeedDeployment(ctx, a.deployment.ID, a.svc.ID, depLog, a.imageName)

	// Refresh system-managed variable group with updated NodePorts.
	if s.varGroups != nil {
		var freshSvc db.Service
		if err := s.db.WithContext(ctx).Preload("Ports").First(&freshSvc, "id = ?", a.svc.ID).Error; err == nil {
			_ = s.varGroups.UpsertSystemGroup(ctx, &freshSvc, a.namespace)
		}
	}

	// Prune old images from the registry (best-effort, non-blocking).
	go s.pruneOldImages(context.Background(), a.svc.ID, a.bc)
}

// ─── Helpers ──────────────────────────────────────────────────────────────────

func (s *DeploymentService) setStatus(id uuid.UUID, status db.DeploymentStatus, log string) {
	s.db.Model(&db.Deployment{}).Where("id = ?", id).Updates(map[string]any{
		"status": status,
		"log":    log,
	})
}

// succeedDeployment writes the terminal state of a deployment that worked, and
// tells the org about it.
//
// It exists because three of the four paths that finish a deployment - a
// direct image deploy, a rollback, a database provision - wrote the rows
// themselves and dispatched nothing, so a stack deploy, which is always
// image-based, was silent on success while its failures were reported. The
// notification belongs with the write, not beside it.
//
// logValue is a string, or a gorm expression for a path that appends to the log
// rather than replacing it. image is written only when non-empty.
func (s *DeploymentService) succeedDeployment(ctx context.Context, deploymentID, serviceID uuid.UUID, logValue any, image string) {
	now := time.Now()
	s.db.Model(&db.Deployment{}).Where("id = ?", deploymentID).Updates(map[string]any{
		"status":      db.DeploymentSuccess,
		"log":         logValue,
		"deployed_at": &now,
	})
	// A build logs what it cloned; record it, so the image can say where it
	// came from when it moves to another level.
	if text, ok := logValue.(string); ok {
		if commit, message := commitFromBuildLog(text); commit != "" {
			s.db.Model(&db.Deployment{}).
				Where("id = ? AND source = ? AND source_commit = ''", deploymentID, db.DeploySourceBuild).
				Updates(map[string]any{"source_commit": commit, "source_commit_message": message})
		}
	}
	svcUpdates := map[string]any{"status": db.ServiceRunning, "deployed_at": &now, "latest_deploy_failed": false}
	var runOnce bool
	s.db.Model(&db.Service{}).Select("run_once").Where("id = ?", serviceID).Scan(&runOnce)
	if runOnce {
		svcUpdates["status"] = db.ServiceCompleted
	}
	if image != "" {
		svcUpdates["image"] = image
	}
	s.db.Model(&db.Service{}).Where("id = ?", serviceID).Updates(svcUpdates)

	// Routes copied into a level with this service go live now that it runs.
	if s.routes != nil {
		s.routes.PublishAwaitingRoutes(ctx, serviceID)
	}
	// Ports published on one address need their port assigned before a route
	// can forward to it, which this deploy has just done.
	if s.tcpRoutes != nil {
		s.tcpRoutes.SyncPublished(ctx, serviceID)
	}

	if s.notif == nil {
		return
	}
	var svc db.Service
	if s.db.WithContext(ctx).Preload("Project").First(&svc, "id = ?", serviceID).Error != nil {
		return
	}
	data := s.notif.ForService(ctx, &svc, svc.Project.Name)
	data.Link = deploymentLink(svc.ProjectID, svc.ID, deploymentID)
	s.notif.Dispatch(ctx, svc.Project.OrganizationID, "deploy.success", data)
}

func deploymentLink(projectID, serviceID, deploymentID uuid.UUID) string {
	return fmt.Sprintf("/projects/%s/services/%s/deployments/%s", projectID, serviceID, deploymentID)
}

func (s *DeploymentService) failDeployment(id uuid.UUID, reason string) {
	s.db.Model(&db.Deployment{}).Where("id = ?", id).Updates(map[string]any{
		"status": db.DeploymentFailed,
		"log":    reason,
	})
	// A failed deployment leaves running what ran before: a build that fails
	// never touches the cluster. So a service that had deployed goes back to
	// running, which the status reconciler then checks against the cluster,
	// and one that never reached the cluster is failed - never stopped, which
	// is how an operator's stop reads. Either way the failure is recorded, and
	// shown beside the status.
	var svc db.Service
	if err := s.db.Where("id = (?)", s.db.Model(&db.Deployment{}).Select("service_id").Where("id = ?", id)).
		First(&svc).Error; err == nil {
		// Something of it reached the cluster before - a deploy, or a start
		// from an image, as a migration does - so it runs that still.
		status := db.ServiceFailed
		if svc.DeployedAt != nil || svc.DeployedSpecHash != "" {
			status = db.ServiceRunning
		}
		s.db.Model(&db.Service{}).Where("id = ?", svc.ID).
			Updates(map[string]any{"status": status, "latest_deploy_failed": true})
	}
	if s.notif != nil {
		var dep db.Deployment
		if s.db.Preload("Service.Project").First(&dep, "id = ?", id).Error == nil {
			ctx := context.Background()
			data := s.notif.ForService(ctx, &dep.Service, dep.Service.Project.Name)
			data.Link = deploymentLink(dep.Service.ProjectID, dep.ServiceID, dep.ID)
			data.Error = failureTail(reason, s.notif.serviceSecrets(ctx, dep.ServiceID))
			s.notif.Dispatch(ctx, dep.Service.Project.OrganizationID, "deploy.failed", data)
		}
	}
}

// ReapplyService re-applies the K8s Deployment for a running service using its
// current DB config (image, env, resources, volume mounts, probes). Called by
// VolumeService after attach/detach so changes take effect without a new build.
func (s *DeploymentService) ReapplyService(ctx context.Context, serviceID uuid.UUID) error {
	if s.k8s == nil {
		return nil
	}
	var svc db.Service
	if err := s.db.WithContext(ctx).Preload("Project").Preload("Ports").First(&svc, "id = ?", serviceID).Error; err != nil {
		return err
	}
	if svc.Status != db.ServiceRunning || svc.Image == "" {
		return nil
	}
	// A service that runs once is not re-run by a change to what it mounts;
	// the next deploy runs it with the change.
	if svc.RunOnce {
		return nil
	}
	// A managed database is a different workload, under a different name, with
	// a claim and the engine's environment. Re-applying it through the
	// application path below would deploy an empty second copy beside its data.
	if svc.Type == db.ServiceTypeDatabase {
		var dc db.DatabaseConfig
		if err := s.db.WithContext(ctx).Where("service_id = ?", serviceID).First(&dc).Error; err != nil {
			return fmt.Errorf("database config not found")
		}
		return s.applyDatabaseWorkload(ctx, &svc, &dc, nil)
	}
	// The namespace may not exist yet: a service can be created with an image
	// and started without ever having been deployed - what the Dokploy
	// migration does, and what any API client can do - and then this is the
	// first thing the project ever puts in the cluster. Every other apply path
	// ensures it; this one has to as well, before the config-file secrets below
	// are written into it.
	if err := appk8s.EnsureNamespace(ctx, s.k8s, svc.Project.Slug); err != nil {
		return err
	}
	wp := s.workloadParams(ctx, &svc, svc.Image, uuid.Nil)
	if s.models != nil {
		there, err := s.models.mountReady(ctx, &svc, &wp)
		if err != nil {
			return err
		}
		if !there {
			// Its models have to be downloaded first, which takes longer than
			// whoever asked can wait: a deployment does it, and says how far
			// it is. What runs now goes on until then.
			_, err := s.deployImage(ctx, svc, svc.Image, "Starting again with its models\n", "Redeploy", Provenance{Source: db.DeploySourceRedeploy})
			return err
		}
	}
	runtime, err := s.sandbox.RuntimeFor(ctx, svc.ProjectID, wp.NodeName)
	if err != nil {
		return err
	}
	wp.RuntimeClass = runtime
	wp.Restricted = svc.Restricted && isLlamaServer(wp.Image)
	if err := appk8s.ApplyDeployment(ctx, s.k8s, wp); err != nil {
		return err
	}
	s.markDeployed(ctx, &svc, svc.Image)
	// The pod alone is not reachable. A deploy follows it with the in-cluster
	// Service and the NodePort a route target is resolved from, and a service
	// that has never been deployed has neither - so re-applying has to publish
	// them too, or the workload runs with nothing able to dial it.
	if err := s.applyPortServices(ctx, &svc, svc.Project.Slug, svc.Ports); err != nil {
		return err
	}
	// And what a deploy does once its ports have addresses: TCP routes for
	// ports published on one address, and every TCP route pointed at the
	// NodePorts just assigned. A service started again - a move retried after
	// one that put itself back - comes up through here, not through a deploy.
	if s.tcpRoutes != nil {
		s.tcpRoutes.SyncPublished(ctx, serviceID)
	}
	return nil
}

// applyPortServices publishes a workload's ports: the in-cluster Service, and
// the NodePort service for the ports that ask to be reachable from the mesh.
// The NodePorts the cluster assigns are written back, because that is what a
// route target resolves to.
func (s *DeploymentService) applyPortServices(ctx context.Context, svc *db.Service, namespace string, ports []db.ServicePort) error {
	if len(ports) == 0 {
		return nil
	}
	specs := toPortSpecs(ports)
	name := appK8sName(svc)
	if err := s.applyInClusterService(ctx, svc, namespace, specs); err != nil {
		return err
	}
	assigned, err := appk8s.ApplyNodePortService(ctx, s.k8s, name, namespace, specs)
	if err != nil {
		return err
	}
	for _, p := range ports {
		np, ok := assigned[p.Name]
		if !ok || np == 0 || int(np) == p.NodePort {
			continue
		}
		if err := s.db.WithContext(ctx).Model(&db.ServicePort{}).Where("id = ?", p.ID).
			Update("node_port", np).Error; err != nil {
			return err
		}
	}
	return nil
}

// markDeployed records what the cluster now runs, so a later apply can tell a
// service that is behind from one that is current. image is what was deployed,
// which for a rollback is an older one than the record carries.
//
// A failure here is logged rather than returned: the rollout happened, and the
// worst a missing fingerprint costs is one redundant rollout later.
func (s *DeploymentService) markDeployed(ctx context.Context, svc *db.Service, image string) {
	spec := storedServiceSpec(*svc)
	spec.Image = image
	hash := fingerprint(spec, portPrintsFromRows(svc.Ports))
	if err := s.db.WithContext(ctx).Model(&db.Service{}).
		Where("id = ?", svc.ID).
		Update("deployed_spec_hash", hash).Error; err != nil {
		log.Printf("deploy: record what %s runs: %v", svc.Name, err)
	}
}

// workloadParams describes a service to the cluster from its stored record: the
// same pod, whichever path re-applies it.
//
// It exists because those paths drifted. Re-applying dropped the service's
// config files, and a rollback dropped its volumes, its probes and its pull
// secret, each invisible at a call site that looked complete. image is passed
// in because a rollback deploys an older one, and deploymentID is what the
// service's environment reports as the current deploy, or Nil when nothing new
// is being deployed.
func (s *DeploymentService) workloadParams(ctx context.Context, svc *db.Service, image string, deploymentID uuid.UUID) appk8s.WorkloadParams {
	portSpecs := toPortSpecs(svc.Ports)
	nodeName := ""
	if svc.NodeID != nil {
		var node db.Node
		if s.db.WithContext(ctx).First(&node, svc.NodeID).Error == nil {
			nodeName = node.Name
		}
	}

	pullSecretName := ""
	if svc.PullRegistryIntegrationID != nil {
		var reg db.RegistryIntegration
		if s.db.WithContext(ctx).First(&reg, svc.PullRegistryIntegrationID).Error == nil {
			pullSecretName = "meshploy-pull-" + svc.PullRegistryIntegrationID.String()[:8]
			_ = appk8s.EnsureRegistryPullSecret(ctx, s.k8s, svc.Project.Slug, pullSecretName, reg.Endpoint, string(reg.Username), string(reg.Password))
		}
	}

	probes := probesOf(svc)
	wp := appk8s.WorkloadParams{
		LivenessProbe:       probes.live,
		ReadinessProbe:      probes.ready,
		StartupProbe:        probes.startup,
		StartSecs:           probes.startSecs,
		Name:                appK8sName(svc),
		Namespace:           svc.Project.Slug,
		Image:               image,
		Ports:               portSpecs,
		ConfigFiles:         s.configMountsFor(ctx, svc.ID, appK8sName(svc), svc.Project.Slug),
		Replicas:            int32(svc.Replicas),
		Env:                 s.serviceEnv(ctx, svc, primaryPort(svc.Ports), deploymentID),
		CPURequest:          svc.CPURequest,
		CPULimit:            svc.CPULimit,
		MemoryRequest:       svc.MemoryRequest,
		MemoryLimit:         svc.MemoryLimit,
		NodeName:            nodeName,
		VolumeMounts:        resolveServiceVolumeMounts(ctx, s.db, svc.ID),
		ImagePullSecretName: pullSecretName,
		Command:             containerCommand(svc.StartCommand, svc.Command),
		Args:                containerArgs(svc.StartCommand, svc.Args),
	}
	return wp
}

// defaultStartSecs is how long an app with a ready check has to answer it the
// first time when it says nothing itself.
const defaultStartSecs = 60

// startSecs is how long a deploy waits for an app to answer its ready check for
// the first time; 0 without one.
func startSecs(svc *db.Service) int32 {
	if svc.ReadyPath == "" {
		return 0
	}
	if svc.ReadyStartSecs > 0 {
		return svc.ReadyStartSecs
	}
	return defaultStartSecs
}

// probes is an app's checks as its workload carries them.
type probes struct {
	live, ready, startup *corev1.Probe
	startSecs            int32
}

// probesOf is the checks an app's workload carries. A command check judges both
// whether the app gets requests and whether it is restarted. A ready check over
// HTTP takes over the first, and holds the second back until the app has
// answered once, so one that loads for minutes is not restarted for it.
func probesOf(svc *db.Service) (p probes) {
	p.live = buildProbeFromService(svc)
	p.ready = p.live
	if svc.ReadyPath == "" {
		return p
	}
	port := svc.ReadyPort
	if port == 0 {
		port = int(primaryPort(svc.Ports))
	}
	get := func(path string, period, failures int32) *corev1.Probe {
		return &corev1.Probe{
			ProbeHandler: corev1.ProbeHandler{
				HTTPGet: &corev1.HTTPGetAction{Path: path, Port: intstr.FromInt32(int32(port))},
			},
			PeriodSeconds: period, TimeoutSeconds: 5, FailureThreshold: failures,
		}
	}
	const every = 5
	p.startSecs = startSecs(svc)
	p.startup = get(svc.ReadyPath, every, (p.startSecs+every-1)/every)
	p.ready = get(svc.ReadyPath, 10, 3)
	if svc.LivePath != "" {
		p.live = get(svc.LivePath, 10, 6)
	}
	return p
}

// buildProbeFromService constructs a K8s exec probe from the healthcheck fields
// stored on the service row. Returns nil when no healthcheck is configured.
func buildProbeFromService(svc *db.Service) *corev1.Probe {
	if svc.HealthcheckCmd == "" {
		return nil
	}
	var cmd []string
	if err := json.Unmarshal([]byte(svc.HealthcheckCmd), &cmd); err != nil || len(cmd) == 0 {
		return nil
	}
	probe := &corev1.Probe{
		ProbeHandler: corev1.ProbeHandler{
			Exec: &corev1.ExecAction{Command: cmd},
		},
	}
	if svc.HealthcheckIntervalSecs > 0 {
		probe.PeriodSeconds = svc.HealthcheckIntervalSecs
	}
	if svc.HealthcheckTimeoutSecs > 0 {
		probe.TimeoutSeconds = svc.HealthcheckTimeoutSecs
	}
	if svc.HealthcheckRetries > 0 {
		probe.FailureThreshold = svc.HealthcheckRetries
	}
	if svc.HealthcheckStartPeriodSecs > 0 {
		probe.InitialDelaySeconds = svc.HealthcheckStartPeriodSecs
	}
	return probe
}

// resolveRegistry returns registry credentials from the build config or
// returns an error if no registry is configured.
//
// A build config with none linked uses the organization's own: its built-in
// registry, or the only one it has. That is what a service made without
// choosing gets - a stack's build: service, a migrated app - and refusing it
// left a monorepo's every build waiting on a setting nobody was asked for.
func (s *DeploymentService) resolveRegistry(ctx context.Context, bc *db.BuildConfig) (host, user, pass string, err error) {
	var reg db.RegistryIntegration
	if bc.RegistryIntegrationID != nil {
		if err := s.db.WithContext(ctx).First(&reg, bc.RegistryIntegrationID).Error; err != nil {
			return "", "", "", fmt.Errorf("registry integration not found")
		}
		return reg.Endpoint, string(reg.Username), string(reg.Password), nil
	}
	fallback, err := s.defaultRegistry(ctx, bc.ServiceID)
	if err != nil {
		return "", "", "", err
	}
	if fallback == nil {
		return "", "", "", fmt.Errorf("no container registry configured: add one in Integrations and link it to this service")
	}
	return fallback.Endpoint, string(fallback.Username), string(fallback.Password), nil
}

// defaultRegistry is the registry a service's builds push to when it names
// none: its organization's built-in one, or its only one. Nil when it has
// several and no built-in, which is a choice left to the operator.
func (s *DeploymentService) defaultRegistry(ctx context.Context, serviceID uuid.UUID) (*db.RegistryIntegration, error) {
	var regs []db.RegistryIntegration
	err := s.db.WithContext(ctx).
		Where("organization_id = (?)", s.db.Table("services").
			Select("projects.organization_id").
			Joins("JOIN projects ON projects.id = services.project_id").
			Where("services.id = ?", serviceID)).
		Order("created_at ASC").Find(&regs).Error
	if err != nil {
		return nil, err
	}
	for i := range regs {
		if regs[i].Provider == db.RegistryBuiltin {
			return &regs[i], nil
		}
	}
	if len(regs) == 1 {
		return &regs[0], nil
	}
	return nil, nil
}

// FindAndTriggerForPush builds every service that tracks the pushed repository
// and branch through this integration.
//
// The delivery URL belongs to the integration, not to a service: what narrows a
// push down is the repository and branch inside the payload. So one push builds
// the services watching that branch of that repository - often one, sometimes
// several when a repository holds more than one service - and nothing else on
// the integration.
//
// Repositories are compared normalized because the two sides are written by
// different hands: the picker stores what the provider calls the repository
// (owner/name, or a GitLab group/subgroup/project path), while a repository
// typed in by hand is often a full https URL.
func (s *DeploymentService) FindAndTriggerForPush(ctx context.Context, integrationID uuid.UUID, repo, branch string, changed []string) {
	var configs []db.BuildConfig
	s.db.WithContext(ctx).
		Where("git_integration_id = ? AND branch = ? AND auto_deploy = true", integrationID, branch).
		Find(&configs)
	pushed := normalizeRepoPath(repo)
	for _, bc := range configs {
		if normalizeRepoPath(bc.GitRepo) != pushed {
			continue
		}
		if !pushTouches(bc.WatchPaths, changed) {
			continue
		}
		go s.Trigger(context.Background(), TriggerInput{ServiceID: bc.ServiceID})
	}
}

// pushTouches decides whether a push is this service's business.
//
// With no watched paths every push builds, which is what deploy-on-push always
// did. With some, a push builds when it touched one of them - the monorepo
// case, where a change to the docs should not rebuild three services.
//
// A push whose file list is unknown builds. Bitbucket does not send one at all,
// and GitHub truncates a large push, so treating "cannot tell" as "nothing
// changed" would quietly stop deploying the moment somebody merged a big
// branch. Building something that did not need it costs a build; not building
// something that did costs a release nobody notices is missing.
func pushTouches(watch db.StringArray, changed []string) bool {
	if len(watch) == 0 || len(changed) == 0 {
		return true
	}
	for _, w := range watch {
		prefix := strings.Trim(strings.TrimSpace(w), "/")
		if prefix == "" {
			return true // a watched path of "/" is the whole repository
		}
		for _, file := range changed {
			f := strings.TrimLeft(file, "/")
			if f == prefix || strings.HasPrefix(f, prefix+"/") {
				return true
			}
			// A watched file rather than a folder.
			if strings.HasPrefix(prefix, f) && prefix == f {
				return true
			}
		}
	}
	return false
}

// normalizeRepoPath reduces a repository to the path the provider knows it by:
// no scheme, no host, no .git, no surrounding slashes. Case is folded because
// GitHub and Bitbucket treat repository names case-insensitively; branch names
// are left alone, since git does not.
func normalizeRepoPath(repo string) string {
	r := strings.ToLower(strings.TrimSpace(repo))
	if i := strings.Index(r, "://"); i >= 0 {
		r = r[i+3:]
		if j := strings.Index(r, "/"); j >= 0 {
			r = r[j+1:] // drop the host
		} else {
			r = ""
		}
	}
	// A URL may carry credentials or a port before the path; both belong to the
	// host, which is already gone by here.
	r = strings.TrimSuffix(strings.Trim(r, "/"), ".git")
	return strings.Trim(r, "/")
}

// TriggerByDeployToken validates the per-service deploy token and triggers a build.
// Used by the generic webhook endpoint (public repos / any git provider).
func (s *DeploymentService) TriggerByDeployToken(ctx context.Context, serviceID uuid.UUID, token string) (*db.Deployment, error) {
	if token == "" {
		return nil, fmt.Errorf("deploy token is required")
	}
	// One answer for a service that does not exist and a wrong token: the
	// caller is anyone. Compared in constant time, so it cannot be guessed
	// byte by byte.
	var bc db.BuildConfig
	err := s.db.WithContext(ctx).Where("service_id = ?", serviceID).First(&bc).Error
	if err != nil || bc.DeployToken == "" || subtle.ConstantTimeCompare([]byte(bc.DeployToken), []byte(token)) != 1 {
		return nil, fmt.Errorf("invalid deploy token")
	}
	return s.Trigger(ctx, TriggerInput{ServiceID: serviceID})
}

// Cancel kills an active build job and marks the deployment as failed.
func (s *DeploymentService) Cancel(ctx context.Context, deploymentID uuid.UUID) error {
	var d db.Deployment
	if err := s.db.WithContext(ctx).Preload("Service.Project").First(&d, "id = ?", deploymentID).Error; err != nil {
		return err
	}
	if d.Status != db.DeploymentBuilding && d.Status != db.DeploymentDeploying && d.Status != db.DeploymentPending {
		return fmt.Errorf("deployment is not active")
	}
	// Delete the K8s Job - this terminates the build pod immediately.
	if s.k8s != nil && d.BuildJobName != "" {
		var svc db.Service
		if err := s.db.WithContext(ctx).Preload("Project").First(&svc, "id = ?", d.ServiceID).Error; err == nil {
			fg := metav1.DeletePropagationForeground
			_ = s.k8s.BatchV1().Jobs(svc.Project.Slug).Delete(ctx, d.BuildJobName, metav1.DeleteOptions{
				PropagationPolicy: &fg,
			})
		}
	}
	return s.db.WithContext(ctx).Model(&db.Deployment{}).Where("id = ?", deploymentID).Updates(map[string]any{
		"status": db.DeploymentFailed,
		"log":    "Cancelled by user.",
	}).Error
}

// cancelActive cancels whatever serviceID has under way, saying why.
func (s *DeploymentService) cancelActive(ctx context.Context, serviceID uuid.UUID, why string) error {
	var active []uuid.UUID
	if err := s.db.WithContext(ctx).Model(&db.Deployment{}).
		Where("service_id = ? AND status IN ?", serviceID, []db.DeploymentStatus{db.DeploymentPending, db.DeploymentBuilding, db.DeploymentDeploying}).
		Pluck("id", &active).Error; err != nil {
		return err
	}
	for _, id := range active {
		if err := s.Cancel(ctx, id); err != nil {
			return err
		}
		if err := s.db.WithContext(ctx).Model(&db.Deployment{}).Where("id = ?", id).Update("log", why).Error; err != nil {
			return err
		}
	}
	return nil
}

// forgetImages finds the images built in level, and returns what removes from
// their registries the ones nothing else has deployed, to call once the
// level's rows are gone.
func (s *DeploymentService) forgetImages(ctx context.Context, level uuid.UUID) (remove func()) {
	type registry struct{ host, user, pass string }
	images := map[string]registry{}
	var configs []db.BuildConfig
	s.db.WithContext(ctx).Preload("RegistryIntegration").
		Where("service_id IN (?)", s.db.Model(&db.Service{}).Select("id").Where("project_id = ?", level)).Find(&configs)
	for _, bc := range configs {
		var built []string
		s.db.WithContext(ctx).Model(&db.Deployment{}).
			Where("service_id = ? AND source = ? AND image <> '' AND image_removed_at IS NULL", bc.ServiceID, db.DeploySourceBuild).
			Distinct().Pluck("image", &built)
		if len(built) == 0 {
			continue
		}
		host, user, pass, err := s.resolveRegistry(ctx, &bc)
		if err != nil {
			continue
		}
		for _, image := range built {
			images[image] = registry{host, user, pass}
		}
	}
	return func() {
		for image, r := range images {
			var used int64
			if err := s.db.Model(&db.Deployment{}).Where("image = ?", image).Count(&used).Error; err == nil && used == 0 {
				deleteRegistryImage(r.host, r.user, r.pass, image)
			}
		}
	}
}

// DeleteRecord removes a deployment record from the database.
// Returns an error if the deployment is still active (cancel it first).
func (s *DeploymentService) DeleteRecord(ctx context.Context, deploymentID uuid.UUID) error {
	var d db.Deployment
	if err := s.db.WithContext(ctx).First(&d, "id = ?", deploymentID).Error; err != nil {
		return err
	}
	if d.Status == db.DeploymentBuilding || d.Status == db.DeploymentDeploying || d.Status == db.DeploymentPending {
		return fmt.Errorf("deployment is still active; cancel it before deleting")
	}
	return s.db.WithContext(ctx).Delete(&db.Deployment{}, "id = ?", deploymentID).Error
}

// ClearBuildCache deletes the buildah layer-cache PVC for the given project
// namespace. It is recreated automatically on the next build.
func (s *DeploymentService) ClearBuildCache(ctx context.Context, namespace string) error {
	if s.k8s == nil {
		return ErrK8sNotConfigured
	}
	return appk8s.DeleteBuildCachePVC(ctx, s.k8s, namespace)
}

// ─── Rollback ─────────────────────────────────────────────────────────────────

// ErrImageRemoved is a rollback to a deployment whose image is no longer in
// the registry: removed to keep the service's images to its limit.
var ErrImageRemoved = errors.New("this deployment's image has been removed from the registry, so it cannot be rolled back to; the service keeps its last images only (Settings, Rollback)")

// Rollback re-deploys the image from a previous successful deployment without
// triggering a new build. Returns a new Deployment record immediately.
func (s *DeploymentService) Rollback(ctx context.Context, deploymentID uuid.UUID) (*db.Deployment, error) {
	if s.k8s == nil {
		return nil, ErrK8sNotConfigured
	}
	var target db.Deployment
	if err := s.db.WithContext(ctx).Preload("Service.Project").Preload("Service.Ports").First(&target, "id = ?", deploymentID).Error; err != nil {
		return nil, fmt.Errorf("deployment not found")
	}
	if target.Status != db.DeploymentSuccess {
		return nil, fmt.Errorf("can only roll back to a successful deployment")
	}
	if target.Image == "" {
		return nil, fmt.Errorf("deployment has no image reference stored")
	}
	if target.ImageRemovedAt != nil {
		return nil, ErrImageRemoved
	}
	// Removed before removals were recorded, or by hand: rolling back to it
	// would leave the new pod unable to pull, so the registry is asked first.
	// Only a clear "not there" refuses; a registry that cannot be asked
	// leaves the rollback to go ahead.
	var bc db.BuildConfig
	if s.db.WithContext(ctx).Where("service_id = ?", target.ServiceID).First(&bc).Error == nil {
		if host, user, pass, err := s.resolveRegistry(ctx, &bc); err == nil {
			if _, status := imageDigest(host, user, pass, target.Image); status == http.StatusNotFound {
				now := time.Now()
				s.db.Model(&db.Deployment{}).Where("id = ?", target.ID).Update("image_removed_at", &now)
				return nil, ErrImageRemoved
			}
		}
	}
	return s.deployImage(ctx, target.Service, target.Image,
		fmt.Sprintf("Rolling back to deployment %s (%s)\n", target.ID.String()[:8], target.Image), "Rollback",
		Provenance{Source: db.DeploySourceRollback, From: &target})
}

// Provenance is where an image being deployed as it is came from: the source,
// and the deployment it was taken from, whose branch and commit it carries.
type Provenance struct {
	Source    string
	FromLevel string
	From      *db.Deployment
}

// DeployImage runs an image that already exists on a service, without building.
// It is what promotion does: the image a lower level built and ran, deployed
// as it is to the level above. note opens the deployment's log.
func (s *DeploymentService) DeployImage(ctx context.Context, serviceID uuid.UUID, image, note string, prov Provenance) (*db.Deployment, error) {
	if s.k8s == nil {
		return nil, ErrK8sNotConfigured
	}
	if image == "" {
		return nil, fmt.Errorf("no image to deploy")
	}
	var svc db.Service
	if err := s.db.WithContext(ctx).Preload("Project").Preload("Ports").First(&svc, "id = ?", serviceID).Error; err != nil {
		return nil, err
	}
	return s.deployImage(ctx, svc, image, note+"\n", "Deploy", prov)
}

// deployImage applies image to svc's workload in the background and records it
// as a deployment. what names the operation in its log and errors.
func (s *DeploymentService) deployImage(ctx context.Context, svc db.Service, image, logLine, what string, prov Provenance) (*db.Deployment, error) {
	if err := checkProjectHold(ctx, s.db, svc.ProjectID); err != nil {
		return nil, err
	}
	if err := s.checkBorrowing(ctx, svc.ID); err != nil {
		return nil, err
	}
	now := time.Now()
	dep := &db.Deployment{
		ServiceID:  svc.ID,
		Status:     db.DeploymentDeploying,
		Image:      image,
		Log:        logLine,
		DeployedAt: &now,
		Source:     prov.Source,
		FromLevel:  prov.FromLevel,
	}
	if f := prov.From; f != nil {
		dep.FromDeploymentID = &f.ID
		dep.SourceBranch, dep.SourceCommit, dep.SourceCommitMessage = f.SourceBranch, f.SourceCommit, f.SourceCommitMessage
	}
	if err := s.db.WithContext(ctx).Create(dep).Error; err != nil {
		return nil, err
	}
	go s.applyImage(svc, dep, what)
	return dep, nil
}

// applyImage puts dep's image in svc's workload and ends dep saying how it
// went.
func (s *DeploymentService) applyImage(svc db.Service, dep *db.Deployment, what string) {
	namespace, image := svc.Project.Slug, dep.Image
	lower := strings.ToLower(what)
	portSpecs := toPortSpecs(svc.Ports)
	wp := s.workloadParams(context.Background(), &svc, image, dep.ID)
	if err := s.startWorkload(context.Background(), &svc, wp, dep.ID, func(line string) { s.appendLog(dep.ID, &dep.Log, line) }); err != nil {
		s.workloadNotStarted(dep.ID, dep.Log, lower+" failed: ", err)
		return
	}
	s.markDeployed(context.Background(), &svc, wp.Image)
	if err := s.applyInClusterService(context.Background(), &svc, namespace, portSpecs); err != nil {
		s.failDeployment(dep.ID, lower+" failed to apply K8s service: "+err.Error())
		return
	}
	assignedNPs, err := appk8s.ApplyNodePortService(context.Background(), s.k8s, appK8sName(&svc), namespace, portSpecs)
	if err != nil {
		s.failDeployment(dep.ID, lower+" failed to apply K8s NodePort service: "+err.Error())
		return
	}
	for _, sp := range svc.Ports {
		if np, ok := assignedNPs[sp.Name]; ok && np != 0 {
			s.db.Model(&db.ServicePort{}).Where("id = ?", sp.ID).Update("node_port", np)
		}
	}
	// A run-once service's image is not "applied" until its run ends: the
	// Job has only been created.
	if svc.RunOnce {
		runLog := dep.Log + what + " started.\n"
		res := s.awaitWorkload(context.Background(), &svc, namespace, func(line string) { s.appendLog(dep.ID, &runLog, line) })
		if !res.Succeeded {
			s.failDeployment(dep.ID, runLog+"\nRun failed: "+res.Reason)
			s.db.Model(&db.Service{}).Where("id = ?", svc.ID).Updates(map[string]any{"image": image, "status": db.ServiceFailed})
			return
		}
		s.succeedDeployment(context.Background(), dep.ID, svc.ID, runLog, image)
		return
	}
	s.succeedDeployment(context.Background(), dep.ID, svc.ID, dep.Log+what+" applied successfully.", image)

	// Publish (or refresh) what other services use to reach this one, as
	// the build path does. A copy promoted into a level starts publishing
	// here, which is what lets the levels below it borrow it.
	if s.varGroups != nil {
		var fresh db.Service
		if err := s.db.Preload("Ports").First(&fresh, "id = ?", svc.ID).Error; err == nil {
			_ = s.varGroups.UpsertSystemGroup(context.Background(), &fresh, namespace)
		}
	}
}

// Retry re-triggers a fresh build+deploy for a failed deployment's service.
func (s *DeploymentService) Retry(ctx context.Context, deploymentID uuid.UUID) (*db.Deployment, error) {
	var dep db.Deployment
	if err := s.db.WithContext(ctx).First(&dep, "id = ?", deploymentID).Error; err != nil {
		return nil, fmt.Errorf("deployment not found")
	}
	if dep.Status != db.DeploymentFailed {
		return nil, fmt.Errorf("can only retry a failed deployment")
	}
	return s.Trigger(ctx, TriggerInput{ServiceID: dep.ServiceID})
}

// ─── Registry cleanup ─────────────────────────────────────────────────────────

// pruneOldImages keeps a service's images to its limit: the images of its
// last ImageRetention successful deployments stay, and the rest are removed
// from the registry and marked removed on their deployments. Called in the
// background after each successful build, and when the limit is set.
func (s *DeploymentService) pruneOldImages(ctx context.Context, serviceID uuid.UUID, bc db.BuildConfig) {
	if !bc.RollbackEnabled || bc.ImageRetention <= 0 {
		return
	}
	var deployments []db.Deployment
	s.db.WithContext(ctx).
		Where("service_id = ? AND status = ? AND image != '' AND image_removed_at IS NULL", serviceID, db.DeploymentSuccess).
		Order("created_at DESC").
		Find(&deployments)
	// Counted in images, not deployments: a redeploy or a rollback runs an
	// image again, and the image a recent deployment runs is kept however
	// old the deployment that first ran it.
	keep := map[string]bool{}
	var old []db.Deployment
	for _, dep := range deployments {
		if keep[dep.Image] || len(keep) < bc.ImageRetention {
			keep[dep.Image] = true
			continue
		}
		old = append(old, dep)
	}
	if len(old) == 0 {
		return
	}
	host, user, pass, err := s.resolveRegistry(ctx, &bc)
	if err != nil {
		return
	}
	// An image this service built may be what another level runs now:
	// promotion deploys it upward as it is. Deleting it would leave production
	// unable to start a pod the next time one is rescheduled, so an image any
	// other service has deployed is kept.
	images := make([]string, 0, len(old))
	for _, dep := range old {
		images = append(images, dep.Image)
	}
	var shared []string
	s.db.WithContext(ctx).Model(&db.Deployment{}).
		Where("image IN ? AND service_id <> ? AND status = ?", images, serviceID, db.DeploymentSuccess).
		Distinct().Pluck("image", &shared)
	for _, img := range shared {
		keep[img] = true
	}
	removed := map[string]bool{}
	for _, dep := range old {
		if keep[dep.Image] {
			continue
		}
		if _, done := removed[dep.Image]; !done {
			removed[dep.Image] = deleteRegistryImage(host, user, pass, dep.Image)
		}
		if removed[dep.Image] {
			now := time.Now()
			s.db.Model(&db.Deployment{}).Where("id = ?", dep.ID).Update("image_removed_at", &now)
		}
	}
}

// PruneImages keeps a service's images to its limit now, rather than after its
// next build: what setting the limit is expected to do.
func (s *DeploymentService) PruneImages(ctx context.Context, serviceID uuid.UUID) {
	var bc db.BuildConfig
	if err := s.db.WithContext(ctx).Where("service_id = ?", serviceID).First(&bc).Error; err != nil {
		return
	}
	go s.pruneOldImages(context.WithoutCancel(ctx), serviceID, bc)
}

// ImagesKept is how many images a service's successful deployments still
// have in the registry, as far as Meshploy knows: the ones a rollback can go
// back to.
func (s *DeploymentService) ImagesKept(ctx context.Context, serviceID uuid.UUID) int {
	var n int64
	s.db.WithContext(ctx).Model(&db.Deployment{}).
		Where("service_id = ? AND status = ? AND image != '' AND image_removed_at IS NULL", serviceID, db.DeploymentSuccess).
		Distinct("image").Count(&n)
	return int(n)
}

// manifestTypes is every manifest a registry may hold an image as: Buildah
// pushes Docker's, BuildKit (Railpack) OCI ones, often an index. Asking for
// Docker's alone found no Railpack image, so none was ever removed.
var manifestTypes = strings.Join([]string{
	"application/vnd.docker.distribution.manifest.v2+json",
	"application/vnd.docker.distribution.manifest.list.v2+json",
	"application/vnd.oci.image.manifest.v1+json",
	"application/vnd.oci.image.index.v1+json",
}, ", ")

// registryManifest is where an image's manifest is: the registry's base URL,
// the repository and the tag. ok is false for an image in another registry,
// or one with no tag.
func registryManifest(host, image string) (base, name, tag string, ok bool) {
	bare := strings.TrimPrefix(strings.TrimPrefix(host, "https://"), "http://")
	bare = strings.TrimSuffix(bare, "/")
	withoutHost, found := strings.CutPrefix(image, bare+"/")
	if !found {
		return "", "", "", false
	}
	lastColon := strings.LastIndex(withoutHost, ":")
	if lastColon < 0 {
		return "", "", "", false
	}
	scheme := "http"
	if strings.HasPrefix(host, "https://") {
		scheme = "https"
	}
	return scheme + "://" + bare, withoutHost[:lastColon], withoutHost[lastColon+1:], true
}

// imageDigest asks the registry for an image's manifest digest. status is
// the registry's answer: 200 with a digest, 404 when it has no such image.
func imageDigest(host, user, pass, image string) (digest string, status int) {
	base, name, tag, ok := registryManifest(host, image)
	if !ok {
		return "", 0
	}
	req, err := http.NewRequest(http.MethodHead, fmt.Sprintf("%s/v2/%s/manifests/%s", base, name, tag), nil)
	if err != nil {
		return "", 0
	}
	req.Header.Set("Accept", manifestTypes)
	if user != "" {
		req.SetBasicAuth(user, pass)
	}
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return "", 0
	}
	resp.Body.Close()
	return resp.Header.Get("Docker-Content-Digest"), resp.StatusCode
}

// deleteRegistryImage removes an image's manifest from the registry, and says
// whether it is gone: deleted now, or not there to begin with. Its layers stay
// on disk until the registry's garbage collection (RegistryGC) runs.
func deleteRegistryImage(host, user, pass, image string) bool {
	digest, status := imageDigest(host, user, pass, image)
	if status == http.StatusNotFound {
		return true
	}
	if status != http.StatusOK || digest == "" {
		return false
	}
	base, name, _, _ := registryManifest(host, image)
	req, err := http.NewRequest(http.MethodDelete, fmt.Sprintf("%s/v2/%s/manifests/%s", base, name, digest), nil)
	if err != nil {
		return false
	}
	if user != "" {
		req.SetBasicAuth(user, pass)
	}
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusAccepted || resp.StatusCode == http.StatusNotFound
}

// ─── Log streaming ────────────────────────────────────────────────────────────

// StreamBuildLogs streams the build log for a deployment as SSE events.
// Each log line is written as "data: <line>\n\n".
// A final "event: done\ndata: \n\n" signals the stream is complete.
// flush is called after each write so the HTTP layer can push data immediately.
func (s *DeploymentService) StreamBuildLogs(ctx context.Context, deploymentID uuid.UUID, w io.Writer, flush func()) error {
	var d db.Deployment
	if err := s.db.WithContext(ctx).First(&d, "id = ?", deploymentID).Error; err != nil {
		return fmt.Errorf("deployment not found")
	}

	sendLine := func(line string) {
		fmt.Fprintf(w, "data: %s\n\n", line)
		flush()
	}
	sendDone := func() {
		fmt.Fprintf(w, "event: done\ndata: \n\n")
		flush()
	}

	// Completed deployment - replay stored log then close.
	if !deploymentInFlight(d.Status) {
		for _, line := range strings.Split(d.Log, "\n") {
			sendLine(line)
		}
		sendDone()
		return nil
	}

	// An image-based deploy builds nothing, so there is no pod to follow and the
	// stored log is the entire record. Every stack service takes this path.
	//
	// Checked before the cluster is: tailing a stored log needs no Kubernetes,
	// and on an instance without it that log holds the reason the deployment is
	// going nowhere - the one thing worth streaming.
	if d.BuildJobName == "" {
		s.streamStoredLog(ctx, d.ID, 0, sendLine)
		sendDone()
		return nil
	}

	if s.k8s == nil {
		sendLine("Kubernetes is not configured on this instance.")
		sendDone()
		return nil
	}

	// Get the namespace from the service's project.
	var svc db.Service
	if err := s.db.WithContext(ctx).Preload("Project").First(&svc, "id = ?", d.ServiceID).Error; err != nil {
		return fmt.Errorf("service not found")
	}
	namespace := svc.Project.Slug

	// Everything already written before the build pod exists - "Build triggered
	// by user …" and any early failure - so the stream is not blank while the
	// pod is scheduled.
	replayed := 0
	if d.Log != "" {
		for _, line := range strings.Split(strings.TrimSuffix(d.Log, "\n"), "\n") {
			sendLine(line)
		}
		replayed = len(d.Log)
	}

	// Wait up to 60 s for the build pod to be scheduled.
	sendLine(fmt.Sprintf("Waiting for build pod (job: %s)…", d.BuildJobName))
	flush()
	podName, err := s.waitForBuildPod(ctx, namespace, d.BuildJobName)
	if err != nil {
		sendLine("Error: " + err.Error())
		sendDone()
		return nil
	}

	// Stream pod logs - wait for the container to be running first (image pull
	// can take tens of seconds). Retry up to 3 minutes.
	sendLine(fmt.Sprintf("Streaming logs from pod %s", podName))
	flush()
	var stream io.ReadCloser
	streamDeadline := time.Now().Add(3 * time.Minute)
	waitStart := time.Now()
	lastReason, lastSaid := "", time.Time{}
	warnedSlow := false
	for {
		req := s.k8s.CoreV1().Pods(namespace).GetLogs(podName, &corev1.PodLogOptions{
			Follow: true,
			// No TailLines - replay all existing output then follow new lines.
			// Needed so reconnecting clients catch up on already-written log output.
		})
		var err error
		stream, err = req.Stream(ctx)
		if err == nil {
			break
		}
		if time.Now().After(streamDeadline) {
			// Give up - kubelet unreachable or container never started.
			sendLine("Warning: cannot stream live logs (" + err.Error() + ")")
			sendLine("Replaying stored log output:")
			var snap db.Deployment
			if snapErr := s.db.WithContext(ctx).First(&snap, "id = ?", d.ID).Error; snapErr == nil && snap.Log != "" {
				for _, line := range strings.Split(snap.Log, "\n") {
					sendLine(line)
				}
			}
			sendDone()
			return nil
		}
		// Say what the container is waiting on when that changes, and again
		// every half minute so a long image pull does not look stuck.
		st := appk8s.PodStarting(ctx, s.k8s, namespace, podName)
		if reason := st.Reason; reason != "" {
			pull := s.pullFor(d.BuildJobName)
			switch {
			case reason != lastReason:
				sendLine(reason + "…")
				lastReason, lastSaid = reason, time.Now()
			case time.Since(lastSaid) >= 30*time.Second:
				line := ""
				if st.Pulling && pull != nil {
					line = pull.line()
				}
				if line == "" {
					line = fmt.Sprintf("%s… (%ds)", reason, int(time.Since(waitStart).Seconds()))
				}
				sendLine(line)
				lastSaid = time.Now()
				if st.Pulling && pull != nil && !warnedSlow && pull.outlasts(appk8s.BuildDeadline) {
					sendLine(slowPullMessage(pull))
					warnedSlow = true
				}
			}
		}
		// A download that is under way is progress, however long it takes:
		// the stream waits for it, as the build does.
		if st.Pulling {
			streamDeadline = time.Now().Add(3 * time.Minute)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(3 * time.Second):
		}
	}
	defer stream.Close()

	scanner := bufio.NewScanner(stream)
	for scanner.Scan() {
		select {
		case <-ctx.Done():
			return nil
		default:
			sendLine(scanner.Text())
		}
	}

	// The build pod's output ending is not the deployment ending: pushing the
	// image, the rollout and its health checks all still write to the stored
	// log. Closing here left the last and most interesting phase unstreamed.
	s.streamStoredLog(ctx, d.ID, replayed, sendLine)

	sendDone()
	return nil
}

// deploymentInFlight reports whether a deployment is still doing work, and so
// whether its log can still grow.
func deploymentInFlight(status db.DeploymentStatus) bool {
	return status == db.DeploymentBuilding ||
		status == db.DeploymentDeploying ||
		status == db.DeploymentPending
}

// streamStoredLog tails the deployment's own log from byte offset `from`,
// emitting each new complete line until the deployment finishes.
//
// This is the only log an image-based deploy has. Nothing is built, so there is
// no build pod to follow - the rollout writes its progress with appendLog and
// that is the whole story. Without this the stream sat waiting for a pod that
// would never exist, and the lines only appeared on a reload, once the finished
// deployment took the replay path instead.
//
// Only whole lines are sent while the deployment is in flight: a poll can land
// mid-write, and half a line rendered in the terminal then completed by the
// next tick reads as corruption.
func (s *DeploymentService) streamStoredLog(ctx context.Context, deploymentID uuid.UUID, from int, sendLine func(string)) {
	sent := from
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()

	for {
		var snap db.Deployment
		if err := s.db.WithContext(ctx).
			Select("status", "log").First(&snap, "id = ?", deploymentID).Error; err != nil {
			return
		}
		done := !deploymentInFlight(snap.Status)

		// A rollback rewrites the log rather than appending to it, so it can get
		// shorter. Re-sending from the start beats slicing out of bounds.
		if sent > len(snap.Log) {
			sent = 0
		}
		pending := snap.Log[sent:]
		if !done {
			// Hold back anything after the last newline until it is complete.
			if idx := strings.LastIndex(pending, "\n"); idx >= 0 {
				pending = pending[:idx+1]
			} else {
				pending = ""
			}
		}
		if pending != "" {
			for _, line := range strings.Split(strings.TrimSuffix(pending, "\n"), "\n") {
				sendLine(line)
			}
			sent += len(pending)
		}

		if done {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// LogOptions controls how runtime logs are fetched or streamed.
type LogOptions struct {
	TailLines int64  // 0 = default (200 for streaming, unlimited for fetch)
	Follow    bool   // stream new lines as they arrive
	Since     string // duration: "1h", "6h", "24h", "7d" — or empty for no filter
}

// parseSinceDuration converts a user-supplied duration string into seconds for
// the K8s SinceSeconds field. Supports Go durations ("1h", "30m") and "Nd" for days.
func parseSinceDuration(s string) *int64 {
	if s == "" {
		return nil
	}
	if d, err := time.ParseDuration(s); err == nil {
		secs := int64(d.Seconds())
		return &secs
	}
	if strings.HasSuffix(s, "d") {
		if n, err := strconv.Atoi(strings.TrimSuffix(s, "d")); err == nil && n > 0 {
			secs := int64(n) * 86400
			return &secs
		}
	}
	return nil
}

// findRuntimePod resolves the pod whose logs a service's Logs tab shows: the
// newest one not being taken down. previous is set when its container is
// waiting to restart after exiting: its own log is then empty or nearly, and
// what explains the crash is the log of the run that exited.
func (s *DeploymentService) findRuntimePod(ctx context.Context, serviceID uuid.UUID) (podName, namespace string, previous *corev1.ContainerStateTerminated, err error) {
	var svc db.Service
	if err := s.db.WithContext(ctx).Preload("Project").First(&svc, "id = ?", serviceID).Error; err != nil {
		return "", "", nil, fmt.Errorf("service not found")
	}
	namespace = svc.Project.Slug
	podSlug := appK8sName(&svc)
	if svc.Type == db.ServiceTypeDatabase {
		var dc db.DatabaseConfig
		if err := s.db.WithContext(ctx).Where("service_id = ?", serviceID).First(&dc).Error; err == nil && dc.Slug != "" {
			podSlug = dc.Slug
		}
	}
	selector := fmt.Sprintf("app=%s,managed-by=meshploy", podSlug)
	pods, err := s.k8s.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{LabelSelector: selector})
	if err != nil || len(pods.Items) == 0 {
		return "", "", nil, errNoRuntimePod
	}
	// One not being taken down over one that is, then the newest: during a
	// rollout the old pod lingers beside the new one.
	better := func(a, b corev1.Pod) bool {
		if (a.DeletionTimestamp == nil) != (b.DeletionTimestamp == nil) {
			return a.DeletionTimestamp == nil
		}
		return a.CreationTimestamp.After(b.CreationTimestamp.Time)
	}
	pod := pods.Items[0]
	for _, p := range pods.Items[1:] {
		if better(p, pod) {
			pod = p
		}
	}
	for _, cs := range pod.Status.ContainerStatuses {
		if cs.State.Waiting != nil && cs.RestartCount > 0 && cs.LastTerminationState.Terminated != nil {
			previous = cs.LastTerminationState.Terminated
		}
		break
	}
	return pod.Name, namespace, previous, nil
}

// errNoRuntimePod is a service with no pod to read logs from: stopped, or
// not started yet.
var errNoRuntimePod = errors.New("no running pod found for this service")

// maxKeptLogBytes bounds the lines kept when a service stops.
const maxKeptLogBytes = 256 << 10

// KeepLastLogs saves the end of what a service's pod wrote, before stopping
// deletes the pod and its logs. Best effort: a service with nothing to read
// keeps what it kept before.
func (s *DeploymentService) KeepLastLogs(ctx context.Context, serviceID uuid.UUID) {
	if s.k8s == nil {
		return
	}
	text, err := s.fetchPodLogs(ctx, serviceID, LogOptions{TailLines: 500})
	if err != nil || strings.TrimSpace(text) == "" {
		return
	}
	if len(text) > maxKeptLogBytes {
		text = text[len(text)-maxKeptLogBytes:]
		if nl := strings.IndexByte(text, '\n'); nl >= 0 {
			text = text[nl+1:]
		}
	}
	now := time.Now()
	s.db.WithContext(ctx).Model(&db.Service{}).Where("id = ?", serviceID).
		Updates(map[string]any{"last_logs": text, "last_logs_at": &now})
}

// keptLogs is what a stopped service wrote last, with the line that says so.
func (s *DeploymentService) keptLogs(ctx context.Context, serviceID uuid.UUID) (header string, lines []string) {
	var svc db.Service
	if s.db.WithContext(ctx).Select("last_logs", "last_logs_at").First(&svc, "id = ?", serviceID).Error != nil ||
		svc.LastLogs == "" || svc.LastLogsAt == nil {
		return "", nil
	}
	header = fmt.Sprintf("No pod is running. These are the last lines it wrote before it was stopped, at %s:",
		svc.LastLogsAt.UTC().Format(time.RFC3339))
	return header, strings.Split(strings.TrimRight(svc.LastLogs, "\n"), "\n")
}

// previousRunNote says the lines shown are the run that exited, not the one
// waiting to start.
func previousRunNote(t *corev1.ContainerStateTerminated) string {
	note := fmt.Sprintf("The container is restarting after it exited with code %d", t.ExitCode)
	if t.Reason != "" && t.Reason != "Error" {
		note += " (" + t.Reason + ")"
	}
	return note + "; these are the lines of the run that exited:"
}

// buildPodLogOptions converts LogOptions into corev1.PodLogOptions.
func buildPodLogOptions(opts LogOptions, defaultTail int64) *corev1.PodLogOptions {
	o := &corev1.PodLogOptions{Follow: opts.Follow, Timestamps: true}
	tail := opts.TailLines
	if tail == 0 && defaultTail > 0 {
		tail = defaultTail
	}
	if tail > 0 {
		o.TailLines = &tail
	}
	if secs := parseSinceDuration(opts.Since); secs != nil {
		o.SinceSeconds = secs
	}
	return o
}

// StreamRuntimeLogs streams live stdout/stderr from the running pod for a
// service. Each line is written as "data: <line>\n\n"; "event: done\ndata: \n\n"
// signals the end of stream.
func (s *DeploymentService) StreamRuntimeLogs(ctx context.Context, serviceID uuid.UUID, opts LogOptions, w io.Writer, flush func()) error {
	sendLine := func(line string) {
		fmt.Fprintf(w, "data: %s\n\n", line)
		flush()
	}
	sendDone := func() {
		fmt.Fprintf(w, "event: done\ndata: \n\n")
		flush()
	}

	if s.k8s == nil {
		sendLine("Kubernetes is not configured on this instance.")
		sendDone()
		return nil
	}

	podName, namespace, previous, err := s.findRuntimePod(ctx, serviceID)
	if errors.Is(err, errNoRuntimePod) {
		if header, lines := s.keptLogs(ctx, serviceID); header != "" {
			sendLine(header)
			for _, l := range lines {
				sendLine(l)
			}
			sendDone()
			return nil
		}
	}
	if err != nil {
		sendLine("Error: " + err.Error())
		sendDone()
		return nil
	}

	logOpts := buildPodLogOptions(opts, 200)
	if previous != nil {
		sendLine(previousRunNote(previous))
		logOpts.Previous, logOpts.Follow = true, false
	} else {
		sendLine(fmt.Sprintf("Streaming logs from pod %s", podName))
	}
	flush()

	stream, err := s.openRuntimeLogs(ctx, namespace, podName, logOpts, sendLine)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		sendLine("Cannot stream live container logs: " + err.Error())
		if nodeUnreachable(err) {
			sendLine("Hint: ensure workers joined k3s with --node-ip=<mesh_ip>")
		}
		sendDone()
		return nil
	}
	defer stream.Close()

	scanner := bufio.NewScanner(stream)
	for scanner.Scan() {
		select {
		case <-ctx.Done():
			return nil
		default:
			sendLine(scanner.Text())
		}
	}

	sendDone()
	return nil
}

// runtimeLogWait bounds how long a log stream waits for a container that is
// still starting, as a new version's is during a rollout.
const runtimeLogWait = 3 * time.Minute

// openRuntimeLogs opens a pod's log stream, waiting while its container is
// still being created: a new version's logs are asked for before it runs, and
// that is a wait, not an error. It says once that the app is starting.
func (s *DeploymentService) openRuntimeLogs(ctx context.Context, namespace, podName string, opts *corev1.PodLogOptions, sendLine func(string)) (io.ReadCloser, error) {
	deadline := time.Now().Add(runtimeLogWait)
	said := false
	for {
		stream, err := s.k8s.CoreV1().Pods(namespace).GetLogs(podName, opts).Stream(ctx)
		if err == nil {
			return stream, nil
		}
		if time.Now().After(deadline) || !s.containerStarting(ctx, namespace, podName) {
			return nil, err
		}
		if !said {
			sendLine("The app is starting; what it prints follows once it runs.")
			said = true
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

// containerStarting is a pod whose container has not run yet and is on its
// way to: scheduled or not, pulling its image, or being created.
func (s *DeploymentService) containerStarting(ctx context.Context, namespace, podName string) bool {
	pod, err := s.k8s.CoreV1().Pods(namespace).Get(ctx, podName, metav1.GetOptions{})
	if err != nil || pod.DeletionTimestamp != nil {
		return false
	}
	if pod.Status.Phase == corev1.PodPending && len(pod.Status.ContainerStatuses) == 0 {
		return true
	}
	for _, cs := range pod.Status.ContainerStatuses {
		if w := cs.State.Waiting; w != nil {
			switch w.Reason {
			case "ContainerCreating", "PodInitializing", "Pending":
				return true
			}
		}
	}
	return false
}

// nodeUnreachable is a log request the API could not carry to the node's
// kubelet, which is what a worker joined on the wrong address looks like.
func nodeUnreachable(err error) bool {
	msg := err.Error()
	for _, s := range []string{"dial tcp", "i/o timeout", "connection refused", "no route to host", ":10250"} {
		if strings.Contains(msg, s) {
			return true
		}
	}
	return false
}

// FetchRuntimeLogs fetches a snapshot of container logs as plain text (no streaming).
// Used by the download endpoint, and to keep a service's last lines when it
// stops. A stopped service gives what it kept.
func (s *DeploymentService) FetchRuntimeLogs(ctx context.Context, serviceID uuid.UUID, opts LogOptions) (string, error) {
	if s.k8s == nil {
		return "Kubernetes is not configured on this instance.\n", nil
	}

	text, err := s.fetchPodLogs(ctx, serviceID, opts)
	if errors.Is(err, errNoRuntimePod) {
		if header, lines := s.keptLogs(ctx, serviceID); header != "" {
			return header + "\n" + strings.Join(lines, "\n") + "\n", nil
		}
	}
	return text, err
}

// fetchPodLogs reads the logs of the pod a service runs now, or of its last
// run while it waits to restart.
func (s *DeploymentService) fetchPodLogs(ctx context.Context, serviceID uuid.UUID, opts LogOptions) (string, error) {
	podName, namespace, previous, err := s.findRuntimePod(ctx, serviceID)
	if err != nil {
		return "", err
	}

	opts.Follow = false
	logOpts := buildPodLogOptions(opts, 0)
	logOpts.Previous = previous != nil
	req := s.k8s.CoreV1().Pods(namespace).GetLogs(podName, logOpts)
	stream, err := req.Stream(ctx)
	if err != nil {
		return "", fmt.Errorf("cannot fetch container logs: %w", err)
	}
	defer stream.Close()

	var buf strings.Builder
	scanner := bufio.NewScanner(stream)
	for scanner.Scan() {
		buf.WriteString(scanner.Text())
		buf.WriteByte('\n')
	}
	return buf.String(), nil
}

// waitForBuildPod polls until the pod for a K8s Job appears, up to 60 s.
func (s *DeploymentService) waitForBuildPod(ctx context.Context, namespace, jobName string) (string, error) {
	deadline := time.Now().Add(60 * time.Second)
	selector := "batch.kubernetes.io/job-name=" + jobName
	for {
		pods, err := s.k8s.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{
			LabelSelector: selector,
		})
		if err == nil && len(pods.Items) > 0 {
			return pods.Items[0].Name, nil
		}
		if time.Now().After(deadline) {
			return "", fmt.Errorf("timed out waiting for build pod (job: %s)", jobName)
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

// rolloutTimeout bounds how long a deploy waits for replicas to become
// available. Generous, because a first pull of a large image on a slow link is
// legitimately slow; a container the cluster has already given up on is
// reported immediately regardless, so this only bounds the ambiguous case.
const rolloutTimeout = 10 * time.Minute

// appendLog adds one line to a deployment's log and persists it, so the log
// streams to the UI while the rollout is still running instead of arriving in
// one block at the end.
func (s *DeploymentService) appendLog(deploymentID uuid.UUID, log *string, line string) {
	if line != "" {
		*log += line + "\n"
	}
	s.db.Model(&db.Deployment{}).Where("id = ?", deploymentID).Update("log", *log)
}

// configMountsFor loads a service's attached config files as workload mounts,
// and writes them into the workload's Secret.
//
// Applied before the Deployment that references the Secret: a pod scheduled
// against a Secret that does not exist yet stays in ContainerCreating until it
// appears, which looks like a stuck deploy rather than an ordering mistake.
func (s *DeploymentService) configMountsFor(ctx context.Context, serviceID uuid.UUID, workload, namespace string) []appk8s.ConfigFileMount {
	if s.configFiles == nil {
		return nil
	}
	files, err := s.configFiles.ForService(ctx, serviceID)
	if err != nil {
		log.Printf("warning: load config files for %s: %v", serviceID, err)
		return nil
	}
	mounts := make([]appk8s.ConfigFileMount, 0, len(files))
	for _, f := range files {
		mounts = append(mounts, appk8s.ConfigFileMount{Path: f.Path, Content: string(f.Content)})
	}
	if err := appk8s.ApplyConfigSecret(ctx, s.k8s, workload, namespace, mounts); err != nil {
		log.Printf("warning: apply config secret for %s: %v", workload, err)
	}
	return mounts
}

// runtimeEnvVars parses a raw .env block into K8s EnvVar slice and ensures
// PORT is set to the container port. The user-supplied value wins if present.
func runtimeEnvVars(envBlock string, port int32) []corev1.EnvVar {
	portStr := fmt.Sprintf("%d", port)
	hasPort := false
	var envs []corev1.EnvVar
	for _, line := range strings.Split(envBlock, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		idx := strings.IndexByte(line, '=')
		if idx < 1 {
			continue
		}
		key := strings.TrimSpace(line[:idx])
		val := strings.TrimSpace(line[idx+1:])
		// Strip surrounding quotes.
		if len(val) >= 2 && ((val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'')) {
			val = val[1 : len(val)-1]
		}
		// Unescape literal \n so multi-line values like PEM keys work.
		val = strings.ReplaceAll(val, `\n`, "\n")
		if key == "PORT" {
			hasPort = true
			portStr = val
		}
		envs = append(envs, corev1.EnvVar{Name: key, Value: val})
	}
	if !hasPort {
		envs = append(envs, corev1.EnvVar{Name: "PORT", Value: portStr})
	}
	return envs
}

// serviceEnv is a service's container environment: its own variables, then its
// attached groups' (its own win on a clash), with ${NAME} references resolved
// against the result (see resolveEnvRefs).
//
// A reference to a name the service does not have, or one that goes round in a
// loop, is left as written and noted in the deployment's log, so a typo shows
// up instead of becoming an empty value. deploymentID is uuid.Nil where there
// is no deployment to note it in.
//
// The service's variables are read here, as its groups' are, and not taken
// from svc: a deploy loads svc when it starts, and what is saved during the
// build must reach what the build starts.
func (s *DeploymentService) serviceEnv(ctx context.Context, svc *db.Service, port int32, deploymentID uuid.UUID) []corev1.EnvVar {
	own := svc.EnvVars
	var now db.Service
	if err := s.db.WithContext(ctx).Select("id", "env_vars").First(&now, "id = ?", svc.ID).Error; err == nil {
		own = now.EnvVars
	}
	groupEnvs, _ := s.varGroups.CollectEnvVars(ctx, svc.ID)
	envs, unknown, looped := resolveEnvRefs(mergeSecretEnvs(runtimeEnvVars(string(own), port), groupEnvs))
	var notes []string
	if len(unknown) > 0 {
		notes = append(notes, "Left as written, not defined for this service: ${"+strings.Join(unknown, "}, ${")+"}")
	}
	if len(looped) > 0 {
		notes = append(notes, "Left as written, their references go round in a loop: "+strings.Join(looped, ", "))
	}
	for _, msg := range notes {
		log.Printf("service %s: %s", svc.Name, msg)
		if deploymentID != uuid.Nil {
			s.db.Model(&db.Deployment{}).Where("id = ?", deploymentID).
				Update("log", gorm.Expr("log || ?", msg+"\n"))
		}
	}
	return envs
}

// mergeSecretEnvs appends secret key-value pairs to the existing env slice,
// skipping any key that the explicit env block already defines (explicit wins).
func mergeSecretEnvs(envs []corev1.EnvVar, secrets map[string]string) []corev1.EnvVar {
	if len(secrets) == 0 {
		return envs
	}
	existing := make(map[string]struct{}, len(envs))
	for _, e := range envs {
		existing[e.Name] = struct{}{}
	}
	for k, v := range secrets {
		if _, ok := existing[k]; !ok {
			envs = append(envs, corev1.EnvVar{Name: k, Value: v})
		}
	}
	return envs
}

// buildEnv is the build block with its ${…} references filled in.
//
// The references may name a runtime variable or one from an attached group, so
// a build step needing a value the service already has does not mean typing it
// twice. Only the build block's own keys reach the builder.
//
// A Dockerfile build's arguments come first, as KEY=VALUE lines too: the
// builder passes every line to a Dockerfile build as --build-arg, and a key the
// build block also sets is the block's, since it comes later.
func (s *DeploymentService) buildEnv(ctx context.Context, a runPipelineArgs) string {
	args := buildArgLines(a.bc.BuildArgs)
	block := string(a.bc.BuildEnvVars)
	if block == "" {
		return args
	}
	groupEnvs, _ := s.varGroups.CollectEnvVars(ctx, a.svc.ID)
	sources := mergeSecretEnvs(runtimeEnvVars(string(a.svc.EnvVars), 0), groupEnvs)
	resolved, unresolved := resolveBuildEnv(block, sources)
	if args != "" {
		resolved = args + "\n" + resolved
	}
	if len(unresolved) > 0 {
		msg := "Build variables left as written, not defined for this service: ${" +
			strings.Join(unresolved, "}, ${") + "}"
		log.Printf("service %s: %s", a.svc.Name, msg)
		s.db.Model(&db.Deployment{}).Where("id = ?", a.deployment.ID).
			Update("log", gorm.Expr("log || ?", msg+"\n"))
	}
	return resolved
}

// runOnceTimeout bounds a run-once service's run: a migration over a large
// table can take a while, and one that has not finished in this time is stuck.
const runOnceTimeout = 60 * time.Minute

// startWorkload puts a service's workload in the cluster: a Deployment kept up,
// or a Job for a service that runs once. Its models are on the machine first,
// for as long as that takes, with say writing how far they are to the log of
// the deployment that waits.
func (s *DeploymentService) startWorkload(ctx context.Context, svc *db.Service, wp appk8s.WorkloadParams, deployment uuid.UUID, say func(string)) error {
	if s.models != nil {
		if err := s.models.mount(ctx, svc, &wp, deployment, say); err != nil {
			return err
		}
	}
	runtime, err := s.sandbox.RuntimeFor(ctx, svc.ProjectID, wp.NodeName)
	if err != nil {
		return err
	}
	wp.RuntimeClass = runtime
	wp.Restricted = svc.Restricted && isLlamaServer(wp.Image)
	if s.placement != nil {
		// Advice: what cannot be read here fails nothing.
		notes, err := s.placement.MemoryNotes(ctx, svc, wp.NodeName)
		if err != nil {
			log.Printf("deploy: memory of %s: %v", svc.Name, err)
		}
		for _, n := range notes {
			say("Note: " + n.Message)
		}
	}
	if svc.RunOnce {
		return appk8s.RunOnce(ctx, s.k8s, wp, svc.RunRetries)
	}
	return appk8s.ApplyDeployment(ctx, s.k8s, wp)
}

// workloadNotStarted ends a deployment whose workload could not be started. One
// that ended while it waited has its own last words; only its service is put
// back to what runs.
func (s *DeploymentService) workloadNotStarted(id uuid.UUID, logText, what string, err error) {
	if !errors.Is(err, errDeployOver) {
		s.failDeployment(id, logText+what+err.Error())
		return
	}
	var svc db.Service
	if s.db.Where("id = (?)", s.db.Model(&db.Deployment{}).Select("service_id").Where("id = ?", id)).First(&svc).Error != nil {
		return
	}
	status := db.ServiceFailed
	if svc.DeployedAt != nil || svc.DeployedSpecHash != "" {
		status = db.ServiceRunning
	}
	// Left alone when a newer deployment is what the service is waiting for.
	s.db.Model(&db.Service{}).
		Where("id = ? AND status = ? AND NOT EXISTS (?)", svc.ID, db.ServiceDeploying,
			s.db.Model(&db.Deployment{}).Select("1").Where("service_id = ? AND status IN ?", svc.ID,
				[]db.DeploymentStatus{db.DeploymentPending, db.DeploymentBuilding, db.DeploymentDeploying})).
		Update("status", status)
}

// awaitWorkload follows what startWorkload started to its outcome: a rollout
// until the pods serve, or a run until it exits, with its output in the log.
func (s *DeploymentService) awaitWorkload(ctx context.Context, svc *db.Service, namespace string, onLine func(string)) appk8s.RolloutResult {
	name := appK8sName(svc)
	if !svc.RunOnce {
		return appk8s.WatchRollout(ctx, s.k8s, name, namespace, rolloutTimeout+time.Duration(startSecs(svc))*time.Second, onLine)
	}
	onLine("Running once…")
	r := appk8s.WaitForJobWith(ctx, s.k8s, namespace, name, appk8s.JobWaitOptions{Timeout: runOnceTimeout, Unschedulable: buildUnschedulableGrace, Container: name})
	for _, line := range strings.Split(strings.TrimRight(r.Log, "\n"), "\n") {
		onLine(line)
	}
	switch {
	case r.Success:
		return appk8s.RolloutResult{Succeeded: true}
	case r.Unschedulable:
		return appk8s.RolloutResult{Reason: "no node can run it"}
	case r.OutOfMemory:
		return appk8s.RolloutResult{Reason: "it ran out of memory"}
	}
	return appk8s.RolloutResult{Reason: "the run did not finish successfully; its output is above"}
}

// buildArgLines writes build arguments as the builder reads them, sorted so a
// build's variables do not change order between runs.
func buildArgLines(args db.EnvVarsMap) string {
	keys := make([]string, 0, len(args))
	for k := range args {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	lines := make([]string, 0, len(keys))
	for _, k := range keys {
		lines = append(lines, k+"="+args[k])
	}
	return strings.Join(lines, "\n")
}

// applyInClusterService publishes a workload under its name inside the
// cluster. A stack's service is reached the way its compose file reaches it:
// by name, on any port, before it is ready unless it has a ready check, and under its container_name and
// network aliases too, so it gets headless Services (ApplyNameService). Any
// other service keeps its ClusterIP Service on its declared ports.
func (s *DeploymentService) applyInClusterService(ctx context.Context, svc *db.Service, namespace string, specs []appk8s.PortSpec) error {
	name := appK8sName(svc)
	if svc.StackID == nil {
		return appk8s.ApplyService(ctx, s.k8s, name, namespace, specs)
	}
	if err := appk8s.ApplyNameService(ctx, s.k8s, name, name, namespace, specs, false, svc.ReadyPath != ""); err != nil {
		return err
	}
	var keep []string
	for _, alias := range svc.DNSAliases {
		if alias == name {
			continue
		}
		if err := appk8s.ApplyNameService(ctx, s.k8s, alias, name, namespace, specs, true, svc.ReadyPath != ""); err != nil {
			return err
		}
		keep = append(keep, alias)
	}
	return appk8s.PruneAliasServices(ctx, s.k8s, name, namespace, keep)
}

// appK8sName returns the Kubernetes object name for an application service.
//
// Every path that names a cluster object for a service must go through this.
// Deploying under one name while status, stop, delete and exec look for another
// is not a cosmetic mismatch - it leaves a running workload nothing can see or
// remove, which is how the orphaned Deployments happened.
//
// Slug is empty on rows created before it existed; those keep resolving to the
// name they were deployed under, so nothing running is renamed.
func appK8sName(svc *db.Service) string {
	if svc.Slug != "" {
		return svc.Slug
	}
	return slugify(svc.Name)
}

// slugify converts a name to a K8s-safe lowercase slug.
// databaseWorkloadName is a managed database's name in the cluster.
func databaseWorkloadName(svc *db.Service, dc *db.DatabaseConfig) string {
	if dc.Slug != "" {
		return dc.Slug
	}
	return slugify(svc.Name)
}

func slugify(s string) string {
	s = strings.ToLower(s)
	s = strings.ReplaceAll(s, " ", "-")
	s = strings.ReplaceAll(s, "_", "-")
	return s
}

// ─── Database provisioning ────────────────────────────────────────────────────

// dbDataPath returns the container data directory for each engine.
func dbDataPath(engine db.DatabaseEngine) string {
	switch engine {
	case db.DatabaseMySQL:
		return "/var/lib/mysql"
	case db.DatabaseRedis, db.DatabaseDragonfly:
		return "/data"
	case db.DatabaseMongoDB:
		return "/data/db"
	case db.DatabaseClickHouse:
		return "/var/lib/clickhouse"
	default: // postgres
		return "/var/lib/postgresql/data"
	}
}

// dbArgs are the container arguments a database needs, replacing the image's
// default ones.
//
// Redis takes its password only as a flag. The official image ignores
// REDIS_PASSWORD, so until this the password Meshploy generates was never
// enforced. $(REDIS_PASSWORD) is expanded by Kubernetes from the container's
// env, so the password is not written into the spec twice.
func dbArgs(dc db.DatabaseConfig) []string {
	if dc.Engine == db.DatabaseRedis && string(dc.DBPassword) != "" {
		return []string{"--requirepass", "$(REDIS_PASSWORD)"}
	}
	return nil
}

// dbEnvVars returns the env vars required to initialise the database container.
func dbEnvVars(dc db.DatabaseConfig) []corev1.EnvVar {
	pass := string(dc.DBPassword)
	switch dc.Engine {
	case db.DatabasePostgres:
		return []corev1.EnvVar{
			{Name: "POSTGRES_DB", Value: dc.DBName},
			{Name: "POSTGRES_USER", Value: dc.DBUser},
			{Name: "POSTGRES_PASSWORD", Value: pass},
			{Name: "PGDATA", Value: "/var/lib/postgresql/data/pgdata"},
		}
	case db.DatabaseMySQL:
		return []corev1.EnvVar{
			{Name: "MYSQL_DATABASE", Value: dc.DBName},
			{Name: "MYSQL_USER", Value: dc.DBUser},
			{Name: "MYSQL_PASSWORD", Value: pass},
			{Name: "MYSQL_ROOT_PASSWORD", Value: pass},
		}
	case db.DatabaseRedis:
		// Only for dbArgs: the official image reads no password from its env.
		if pass != "" {
			return []corev1.EnvVar{{Name: "REDIS_PASSWORD", Value: pass}}
		}
		return nil
	case db.DatabaseDragonfly:
		// Dragonfly reads any of its flags from a DFLY_-prefixed variable.
		if pass != "" {
			return []corev1.EnvVar{{Name: "DFLY_requirepass", Value: pass}}
		}
		return nil
	case db.DatabaseClickHouse:
		return []corev1.EnvVar{
			{Name: "CLICKHOUSE_DB", Value: dc.DBName},
			{Name: "CLICKHOUSE_USER", Value: dc.DBUser},
			{Name: "CLICKHOUSE_PASSWORD", Value: pass},
		}
	case db.DatabaseMongoDB:
		return []corev1.EnvVar{
			{Name: "MONGO_INITDB_ROOT_USERNAME", Value: dc.DBUser},
			{Name: "MONGO_INITDB_ROOT_PASSWORD", Value: pass},
			{Name: "MONGO_INITDB_DATABASE", Value: dc.DBName},
		}
	default:
		return nil
	}
}

// applyDatabaseWorkload puts a managed database into the cluster: its claim,
// its pod, the Service its name resolves to, the alias a compose file reaches
// it by, and its mesh exposure.
//
// Shared by provisioning one and by starting one that was stopped. Those have
// to produce the same database, and for a while they did not: starting went
// through the application path, which names the workload after the service
// rather than the database, carries no claim and none of the engine's
// environment - so a stopped database "started" as an empty second workload
// beside its own data.
//
// log is optional; a start has nothing to write a deployment log to.
func (s *DeploymentService) applyDatabaseWorkload(ctx context.Context, svc *db.Service, dc *db.DatabaseConfig, log func(string)) error {
	if log == nil {
		log = func(string) {}
	}
	namespace := ""
	var project db.Project
	if err := s.db.Where("id = ?", svc.ProjectID).First(&project).Error; err == nil {
		namespace = project.Slug
	}

	log("Ensuring namespace " + namespace + "…")
	if err := appk8s.EnsureNamespace(ctx, s.k8s, namespace); err != nil {
		return fmt.Errorf("failed to ensure namespace: %w", err)
	}

	nodeName := ""
	if svc.NodeID != nil {
		var node db.Node
		if err := s.db.Where("id = ?", svc.NodeID).First(&node).Error; err == nil {
			nodeName = node.Name
		}
	}

	slug := databaseWorkloadName(svc, dc)

	// Load the service's single "db" port.
	var dbPorts []db.ServicePort
	s.db.Where("service_id = ?", svc.ID).Find(&dbPorts)
	dbPort := primaryPort(dbPorts)

	log("Applying database workload…")
	dbProbe := buildProbeFromService(svc)
	wp := appk8s.DatabaseWorkloadParams{
		Name:           slug,
		Namespace:      namespace,
		Image:          svc.Image,
		Port:           dbPort,
		Env:            dbEnvVars(*dc),
		Args:           dbArgs(*dc),
		StorageGB:      dc.StorageGB,
		DataPath:       dbDataPath(dc.Engine),
		NodeName:       nodeName,
		LivenessProbe:  dbProbe,
		ReadinessProbe: dbProbe,
		// A database stays on the host's kernel in a sandboxed project too:
		// see SandboxService.
	}
	if err := appk8s.ApplyDatabaseDeployment(ctx, s.k8s, wp); err != nil {
		return fmt.Errorf("failed to apply K8s workload: %w", err)
	}
	// ClusterIP service for intra-cluster access (database ports are never public-routed).
	dbPortSpecs := toPortSpecs(dbPorts)
	if err := appk8s.ApplyService(ctx, s.k8s, slug, namespace, dbPortSpecs); err != nil {
		return fmt.Errorf("failed to apply K8s service: %w", err)
	}
	// Publish the database under its service name too. A compose spec reaches
	// a database by the name its author wrote - "umami-db" - while the
	// workload is deployed under a suffixed slug, so without this the
	// connection string in every database-backed template resolves to nothing
	// in the cluster. Best-effort: the suffixed name still works, and losing
	// the alias should not fail a database that provisioned correctly.
	if alias := slugify(svc.Name); alias != slug {
		if err := appk8s.ApplyAliasService(ctx, s.k8s, alias, slug, namespace, dbPortSpecs); err != nil {
			log("warning: alias service " + alias + ": " + err.Error())
		}
	}

	// Re-publish on the mesh when the operator asked for it. An apply that
	// skipped this would quietly withdraw a database someone exposed, since the
	// NodePort Service belongs to the workload being replaced.
	fresh := *svc
	fresh.Ports = dbPorts
	fresh.Project = project
	if assigned, err := applyDatabaseMeshExposure(ctx, s.k8s, dc, &fresh, dc.MeshExposed, dc.NodePort); err != nil {
		log("warning: mesh access: " + err.Error())
	} else if assigned != dc.NodePort {
		s.db.Model(&db.DatabaseConfig{}).Where("id = ?", dc.ID).Update("node_port", assigned)
	}

	// Regenerated on every apply, not only at creation: the group carries the
	// connection apps use, and redeploying the database is how an operator
	// refreshes it.
	if s.varGroups != nil {
		if err := s.varGroups.UpsertSystemGroup(ctx, &fresh, namespace); err != nil {
			log("warning: refresh variables: " + err.Error())
		}
	}
	return nil
}

func (s *DeploymentService) provisionDatabase(ctx context.Context, svc *db.Service) (*db.Deployment, error) {
	var dc db.DatabaseConfig
	if err := s.db.WithContext(ctx).Where("service_id = ?", svc.ID).First(&dc).Error; err != nil {
		return nil, fmt.Errorf("database config not found")
	}

	deploymentID := uuid.New()
	deployment := db.Deployment{
		Base:      db.Base{ID: deploymentID},
		ServiceID: svc.ID,
		Status:    db.DeploymentDeploying,
		Image:     svc.Image,
		Log:       "Provisioning database…\n",
	}
	if err := s.db.WithContext(ctx).Create(&deployment).Error; err != nil {
		return nil, fmt.Errorf("create deployment record: %w", err)
	}

	go func() {
		bgCtx := context.Background()
		appendLog := func(msg string) {
			s.db.Model(&db.Deployment{}).Where("id = ?", deploymentID).
				Update("log", gorm.Expr("log || ?", msg+"\n"))
		}
		if err := s.applyDatabaseWorkload(bgCtx, svc, &dc, appendLog); err != nil {
			s.failDeployment(deploymentID, err.Error())
			return
		}
		s.markDeployed(bgCtx, svc, svc.Image)
		s.succeedDeployment(bgCtx, deploymentID, svc.ID, gorm.Expr("log || ?", "Database provisioned successfully.\n"), "")
	}()

	return &deployment, nil
}

// ResetDatabase deletes the data PVC and re-provisions the database workload.
// All stored data is permanently lost.
func (s *DeploymentService) ResetDatabase(ctx context.Context, serviceID uuid.UUID) (*db.Deployment, error) {
	if s.k8s == nil {
		return nil, ErrK8sNotConfigured
	}
	var svc db.Service
	if err := s.db.WithContext(ctx).Preload("Project").First(&svc, "id = ?", serviceID).Error; err != nil {
		return nil, fmt.Errorf("service not found")
	}
	if svc.Type != db.ServiceTypeDatabase {
		return nil, fmt.Errorf("reset is only supported for database services")
	}

	namespace := svc.Project.Slug
	var dc db.DatabaseConfig
	_ = s.db.WithContext(ctx).Where("service_id = ?", serviceID).First(&dc).Error
	slug := dc.Slug
	if slug == "" {
		slug = slugify(svc.Name)
	}

	// Scale to 0 first so the PVC is not in use.
	if err := appk8s.ScaleDeployment(ctx, s.k8s, slug, namespace, 0); err != nil {
		return nil, fmt.Errorf("scale down before reset: %w", err)
	}
	if err := appk8s.DeleteDatabasePVC(ctx, s.k8s, slug, namespace); err != nil {
		return nil, fmt.Errorf("delete PVC: %w", err)
	}

	// Mark service stopped, then re-provision.
	s.db.Model(&db.Service{}).Where("id = ?", serviceID).Update("status", db.ServiceStopped)
	return s.provisionDatabase(ctx, &svc)
}

// buildCommitLine is what the builder logs after cloning: the short hash and
// the subject. Older builder images logged only the hash, on the clone line.
var (
	buildCommitLine = regexp.MustCompile(`Commit: ([0-9a-f]{7,40}) ([^\r\n\x1b]*)`)
	buildCloneLine  = regexp.MustCompile(`Cloned successfully \(([0-9a-f]{7,40})\)`)
)

// commitFromBuildLog finds the commit a build cloned, and its subject line.
func commitFromBuildLog(log string) (commit, message string) {
	if m := buildCommitLine.FindStringSubmatch(log); m != nil {
		message = strings.TrimSpace(m[2])
		if len(message) > 200 {
			message = message[:200]
		}
		return m[1], message
	}
	if m := buildCloneLine.FindStringSubmatch(log); m != nil {
		return m[1], ""
	}
	return "", ""
}

// checkBorrowing refuses a deploy whose variables would come from a level
// below the service's, or give a preview production's database. Any other
// failure to read them is left to the deploy.
func (s *DeploymentService) checkBorrowing(ctx context.Context, serviceID uuid.UUID) error {
	if s.varGroups == nil {
		return nil
	}
	if err := s.varGroups.CheckBorrowing(ctx, serviceID); errors.Is(err, ErrBorrowFromBelow) || errors.Is(err, ErrPreviewProductionDatabase) {
		return err
	}
	return s.varGroups.checkTypedDatabases(ctx, serviceID)
}

// ImageOrigin is where a deployment's image came from.
type ImageOrigin struct {
	// Arrival is how the image reached this service: build or image when it
	// was made here, promotion or bring_down when it came from another level.
	// Redeploys and rollbacks are looked through, since they only run again
	// an image that arrived some other way. Empty for deployments made before
	// provenance was recorded.
	Arrival string
	// BuiltAt is when the image was made: the build or first deploy that
	// produced it, wherever that was. It orders images between levels; a
	// redeploy or rollback today does not make an old image newer.
	BuiltAt time.Time
}

// ImageOrigin follows d back through the deployments it took its image from.
func (s *DeploymentService) ImageOrigin(ctx context.Context, d db.Deployment) ImageOrigin {
	out := ImageOrigin{Arrival: d.Source, BuiltAt: d.CreatedAt}
	cur := d
	arrived := d.Source != db.DeploySourceRollback && d.Source != db.DeploySourceRedeploy
	for hops := 0; cur.FromDeploymentID != nil && hops < 50; hops++ {
		var prev db.Deployment
		if err := s.db.WithContext(ctx).First(&prev, "id = ?", *cur.FromDeploymentID).Error; err != nil {
			break
		}
		if !arrived {
			out.Arrival = prev.Source
			arrived = prev.Source != db.DeploySourceRollback && prev.Source != db.DeploySourceRedeploy
		}
		out.BuiltAt = prev.CreatedAt
		cur = prev
	}
	if !arrived {
		out.Arrival = ""
	}
	return out
}

// ErrNothingToRedeploy is Redeploy on a service that has never run.
var ErrNothingToRedeploy = errors.New("nothing to redeploy: this service has not deployed successfully yet")

// Redeploy runs the image serviceID runs now again, as it is: for changed
// variables, without building, and without changing where the image came
// from.
func (s *DeploymentService) Redeploy(ctx context.Context, serviceID uuid.UUID) (*db.Deployment, error) {
	var last db.Deployment
	if err := s.db.WithContext(ctx).
		Where("service_id = ? AND status = ? AND image <> ''", serviceID, db.DeploymentSuccess).
		Order("created_at DESC").First(&last).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNothingToRedeploy
		}
		return nil, err
	}
	var svc db.Service
	if err := s.db.WithContext(ctx).Preload("Project").Preload("Ports").First(&svc, "id = ?", serviceID).Error; err != nil {
		return nil, err
	}
	return s.deployImage(ctx, svc, last.Image,
		fmt.Sprintf("Redeploying the current image (%s)\n", last.Image), "Redeploy",
		Provenance{Source: db.DeploySourceRedeploy, From: &last})
}

// containerCommand is what replaces the image's ENTRYPOINT: the console's
// start command, run through the image's shell, when one is set; otherwise the
// service's own command (from a stack's compose file), or nothing, which keeps
// the image's.
func containerCommand(start string, command db.StringArray) []string {
	if start != "" {
		return []string{"/bin/sh", "-c", start}
	}
	return command
}

// containerArgs is what replaces the image's CMD: nothing under a start
// command, which is the whole command line; otherwise the service's own args.
func containerArgs(start string, args db.StringArray) []string {
	if start != "" {
		return nil
	}
	return args
}
