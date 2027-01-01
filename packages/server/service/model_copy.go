package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	db "github.com/meshploy/packages/db"
	appk8s "github.com/meshploy/packages/server/k8s"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// A model's copy is its files in one claim, for one project or level, on one
// machine. Its row says how far it is, and the cluster's job does the work:
// advance brings the row in line with the job and is called by whoever is
// waiting, a deploy or the reconciler, so an API restart loses nothing.

// modelFetch is what the fetcher reads (apps/fetcher).
type modelFetch struct {
	Dir      string           `json:"dir"`
	MaxBytes int64            `json:"max_bytes"`
	Files    []modelFetchFile `json:"files"`
	Recheck  bool             `json:"recheck,omitempty"`
}

type modelFetchFile struct {
	Path   string `json:"path"`
	URL    string `json:"url,omitempty"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

func (s *ModelService) fetchSpec(m *db.Model, recheck bool) string {
	spec := modelFetch{Dir: appk8s.ModelDir, MaxBytes: int64(m.StorageGB) << 30, Recheck: recheck}
	for _, f := range m.Files {
		from := string(f.URL)
		if m.Source == db.ModelHuggingFace {
			from = s.hub.fileURL(m.Repo, m.Revision, f.Path)
		}
		spec.Files = append(spec.Files, modelFetchFile{Path: f.Path, URL: from, Size: f.SizeBytes, SHA256: f.SHA256})
	}
	b, _ := json.Marshal(spec)
	return string(b)
}

// downloadName is a copy's job for its present attempt.
func downloadName(c *db.ModelCopy) string { return fmt.Sprintf("%s-%d", c.ClaimName, c.Attempt) }

// begin makes sure m has a copy for projectID on the node and that it is
// there or on its way. A copy that failed, or whose files are gone, is
// started again.
func (s *ModelService) begin(ctx context.Context, m *db.Model, project *db.Project, node PlacementNode) (*db.ModelCopy, error) {
	var c db.ModelCopy
	key := db.ModelCopy{ModelID: m.ID, SpecHash: m.SpecHash, ProjectID: project.ID, NodeID: node.ID}
	err := s.db.WithContext(ctx).Where(&key).First(&c).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		// The model itself counts as its first copy's storage; each further
		// one takes as much again.
		var others int64
		if err := s.db.WithContext(ctx).Model(&db.ModelCopy{}).Where("model_id = ? AND spec_hash = ?", m.ID, m.SpecHash).Count(&others).Error; err != nil {
			return nil, err
		}
		if others > 0 {
			if err := checkProjectQuota(ctx, s.db.WithContext(ctx), project.ID, QuotaVolume, m.StorageGB); err != nil {
				return nil, err
			}
		}
		c = key
		c.ID = uuid.New()
		c.ClaimName = "model-" + strings.ReplaceAll(c.ID.String(), "-", "")[:12]
		c.StorageGB = m.StorageGB
		c.Status, c.Attempt, c.LastUsedAt = db.ModelDownloading, 1, time.Now()
		if err := s.db.WithContext(ctx).Create(&c).Error; err != nil {
			// Another deploy made it a moment ago.
			if s.db.WithContext(ctx).Where(&key).First(&c).Error != nil {
				return nil, err
			}
		}
	} else if err != nil {
		return nil, err
	}
	again := c.Status == db.ModelFailed
	if c.Status == db.ModelReady {
		claim, err := appk8s.GetVolumePVCStatus(ctx, s.k8s, c.ClaimName, project.Slug)
		if err != nil {
			return nil, err
		}
		again = !claim.Exists || claim.Phase == "Lost"
	}
	if more := m.StorageGB - c.StorageGB; again && more > 0 {
		if err := checkProjectQuota(ctx, s.db.WithContext(ctx), project.ID, QuotaVolume, more); err != nil {
			return nil, err
		}
		if err := s.db.WithContext(ctx).Model(&db.ModelCopy{}).Where("id = ?", c.ID).Update("storage_gb", m.StorageGB).Error; err != nil {
			return nil, err
		}
	}
	if again {
		if err := s.restart(ctx, &c, false); err != nil {
			return nil, err
		}
	}
	c.Project = *project
	return &c, s.advance(ctx, &c)
}

// restart puts a copy back to downloading, as a new attempt. Two callers at
// once make one attempt.
func (s *ModelService) restart(ctx context.Context, c *db.ModelCopy, recheck bool) error {
	if err := s.db.WithContext(ctx).Model(&db.ModelCopy{}).
		Where("id = ? AND attempt = ? AND status <> ?", c.ID, c.Attempt, db.ModelDownloading).
		Updates(map[string]any{
			"status": db.ModelDownloading, "attempt": c.Attempt + 1, "recheck": recheck, "message": "", "bytes_done": 0, "last_used_at": time.Now(),
		}).Error; err != nil {
		return err
	}
	return s.db.WithContext(ctx).First(c, "id = ?", c.ID).Error
}

// modelStartGrace is how long a download's pod may take to start, pulling its
// image included, before the copy is given up on.
const modelStartGrace = 15 * time.Minute

// advance brings a downloading copy in line with its job, starting the job if
// there is none.
func (s *ModelService) advance(ctx context.Context, c *db.ModelCopy) error {
	if c.Status != db.ModelDownloading {
		return nil
	}
	if c.Project.ID == uuid.Nil {
		if err := s.db.WithContext(ctx).First(&c.Project, "id = ?", c.ProjectID).Error; err != nil {
			return err
		}
	}
	namespace, name := c.Project.Slug, downloadName(c)
	st, err := appk8s.GetModelDownload(ctx, s.k8s, namespace, name)
	if err != nil {
		return err
	}
	if !st.Exists {
		return s.start(ctx, c)
	}
	said := readFetcher(s.output(ctx, namespace, name))
	switch {
	case st.Succeeded:
		if said.result == nil {
			return s.settle(ctx, c, db.ModelFailed, "the download finished without saying what it downloaded")
		}
		return s.finish(ctx, c, said)
	case st.Failed:
		why := said.failure
		if why == "" {
			why = st.Reason
		}
		if why == "" {
			why = "the download was stopped before it finished"
		}
		return s.settle(ctx, c, db.ModelFailed, why)
	case !st.Running && time.Since(st.Since) > modelStartGrace:
		return s.settle(ctx, c, db.ModelFailed, "the download could not start: "+st.Waiting)
	}
	if said.done != c.BytesDone || said.total != c.BytesTotal {
		if said.total > 0 {
			c.BytesDone, c.BytesTotal = said.done, said.total
			return s.db.WithContext(ctx).Model(&db.ModelCopy{}).Where("id = ? AND attempt = ?", c.ID, c.Attempt).
				Updates(map[string]any{"bytes_done": c.BytesDone, "bytes_total": c.BytesTotal}).Error
		}
	}
	return nil
}

func (s *ModelService) output(ctx context.Context, namespace, job string) string {
	if s.readLog != nil {
		return s.readLog(ctx, namespace, job)
	}
	return appk8s.ModelDownloadLog(ctx, s.k8s, namespace, job)
}

// start creates a copy's claim and its job.
func (s *ModelService) start(ctx context.Context, c *db.ModelCopy) error {
	var m db.Model
	if err := s.db.WithContext(ctx).Preload("Files", byPath).First(&m, "id = ?", c.ModelID).Error; err != nil {
		return err
	}
	if m.SpecHash != c.SpecHash {
		return s.settle(ctx, c, db.ModelFailed, "the model was changed while it downloaded")
	}
	m.StorageGB = c.StorageGB
	var node db.Node
	if err := s.db.WithContext(ctx).First(&node, "id = ?", c.NodeID).Error; err != nil {
		return err
	}
	placed, err := s.nodeNamed(ctx, node.OrganizationID, node.ID)
	if err != nil {
		return err
	}
	namespace := c.Project.Slug
	if err := appk8s.EnsureNamespace(ctx, s.k8s, namespace); err != nil {
		return err
	}
	if err := appk8s.EnsureVolumePVC(ctx, s.k8s, c.ClaimName, namespace, m.StorageGB, placed.K8sName); err != nil {
		return fmt.Errorf("storage for %s: %w", m.Name, err)
	}
	token, err := s.tokenFor(ctx, m.ProjectID, m.CredentialID)
	if err != nil {
		return s.settle(ctx, c, db.ModelFailed, "its token could not be read: "+err.Error())
	}
	return appk8s.StartModelDownload(ctx, s.k8s, appk8s.ModelDownload{
		Name: downloadName(c), Namespace: namespace, Image: s.image, ClaimName: c.ClaimName, NodeName: placed.K8sName,
		Spec: s.fetchSpec(&m, c.Recheck), Token: token,
	})
}

// fetcherSaid is what a download's output says.
type fetcherSaid struct {
	done, total int64
	warning     string
	failure     string
	result      []modelFetchFile
}

func readFetcher(output string) (out fetcherSaid) {
	for _, line := range strings.Split(output, "\n") {
		kind, text, _ := strings.Cut(strings.TrimSpace(line), " ")
		switch kind {
		case "progress":
			_, _ = fmt.Sscanf(text, "%d %d", &out.done, &out.total)
		case "warning":
			out.warning = text
		case "error":
			out.failure = text
		case "result":
			_ = json.Unmarshal([]byte(text), &out.result)
		}
	}
	return out
}

// finish records what a download brought. The first download of a file whose
// checksum nobody knew decides it, and every later one must match.
func (s *ModelService) finish(ctx context.Context, c *db.ModelCopy, said fetcherSaid) error {
	var total int64
	wrong := ""
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var m db.Model
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&m, "id = ?", c.ModelID).Error; err != nil {
			return err
		}
		for _, f := range said.result {
			total += f.Size
			if m.SpecHash != c.SpecHash {
				continue // these are the files of what the model was before
			}
			var row db.ModelFile
			if err := tx.First(&row, "model_id = ? AND path = ?", m.ID, f.Path).Error; err != nil {
				return err
			}
			switch {
			case row.SHA256 == "":
				if err := tx.Model(&row).Updates(map[string]any{
					"sha256": f.SHA256, "size_bytes": f.Size, "checked_against": db.ChecksumFirst,
				}).Error; err != nil {
					return err
				}
			case row.SHA256 != f.SHA256:
				wrong = f.Path + " is not the file that was downloaded first: the source changed it"
			case row.SizeBytes == 0:
				if err := tx.Model(&row).Update("size_bytes", f.Size).Error; err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if wrong != "" {
		return s.settle(ctx, c, db.ModelFailed, wrong)
	}
	c.BytesDone, c.BytesTotal = total, total
	return s.settle(ctx, c, db.ModelReady, said.warning)
}

// settle ends a copy's attempt.
func (s *ModelService) settle(ctx context.Context, c *db.ModelCopy, status, message string) error {
	if err := s.db.WithContext(ctx).Model(&db.ModelCopy{}).Where("id = ? AND attempt = ?", c.ID, c.Attempt).
		Updates(map[string]any{"status": status, "message": message, "bytes_done": c.BytesDone, "bytes_total": c.BytesTotal}).Error; err != nil {
		return err
	}
	c.Status, c.Message = status, message
	if err := appk8s.DeleteModelDownload(ctx, s.k8s, c.Project.Slug, downloadName(c)); err != nil {
		log.Printf("models: tidy the download %s: %v", downloadName(c), err)
	}
	return nil
}

func (s *ModelService) nodeNamed(ctx context.Context, orgID, nodeID uuid.UUID) (PlacementNode, error) {
	p, err := s.placement.Get(ctx, orgID)
	if err != nil {
		return PlacementNode{}, err
	}
	for _, n := range p.Nodes {
		if n.ID == nodeID && n.K8sName != "" {
			return n, nil
		}
	}
	return PlacementNode{}, errors.New("its machine is not in the cluster")
}

// chooseNode picks the machine a service with models runs on: the one it is
// pinned to, else the one its volumes are on, else one that has the files
// already, else the one with the most memory free.
func (s *ModelService) chooseNode(ctx context.Context, svc *db.Service, attached []AttachedModel, claims []string) (PlacementNode, error) {
	var project db.Project
	if err := s.db.WithContext(ctx).First(&project, "id = ?", svc.ProjectID).Error; err != nil {
		return PlacementNode{}, err
	}
	p, err := s.placement.Get(ctx, project.OrganizationID)
	if err != nil {
		return PlacementNode{}, err
	}
	if svc.NodeID != nil {
		for _, n := range p.Nodes {
			if n.ID != *svc.NodeID {
				continue
			}
			if n.K8sName == "" || !n.Online {
				return n, fmt.Errorf("%s, which the service is pinned to, is not online in the cluster", n.Name)
			}
			return n, nil
		}
		return PlacementNode{}, errors.New("the machine the service is pinned to is gone")
	}
	for _, claim := range claims {
		st, err := appk8s.GetVolumePVCStatus(ctx, s.k8s, claim, project.Slug)
		if err != nil {
			return PlacementNode{}, err
		}
		for _, n := range p.Nodes {
			if st.Node != "" && n.K8sName == st.Node {
				return n, nil
			}
		}
	}

	var specs []string
	for _, a := range attached {
		specs = append(specs, a.Model.SpecHash)
	}
	var ready []db.ModelCopy
	if err := s.db.WithContext(ctx).Where("project_id = ? AND spec_hash IN ? AND status = ?", project.ID, specs, db.ModelReady).Find(&ready).Error; err != nil {
		return PlacementNode{}, err
	}
	has := map[uuid.UUID]int64{}
	for _, c := range ready {
		has[c.NodeID] += max(c.BytesTotal, 1)
	}
	var fits []PlacementNode
	var refused error
	for _, n := range p.Nodes {
		if !n.TakesWorkloads {
			continue
		}
		if s.sandbox != nil {
			if _, err := s.sandbox.RuntimeFor(ctx, svc.ProjectID, n.K8sName); err != nil {
				refused = err
				continue
			}
		}
		fits = append(fits, n)
	}
	if len(fits) == 0 {
		if refused != nil {
			return PlacementNode{}, refused
		}
		return PlacementNode{}, errors.New("no online machine takes apps")
	}
	// Having the files is worth nothing where the app itself does not fit.
	request := memoryBytes(svc.MemoryRequest)
	short := func(n PlacementNode) bool { return n.AllocatableMemory-n.RequestedMemory < request }
	slices.SortStableFunc(fits, func(a, b PlacementNode) int {
		if short(a) != short(b) {
			if short(a) {
				return 1
			}
			return -1
		}
		if d := has[b.ID] - has[a.ID]; d != 0 {
			return sign(d)
		}
		return sign((b.AllocatableMemory - b.RequestedMemory) - (a.AllocatableMemory - a.RequestedMemory))
	})
	return fits[0], nil
}

func sign(n int64) int {
	switch {
	case n > 0:
		return 1
	case n < 0:
		return -1
	}
	return 0
}

// errDeployOver is a deployment that ended, by being cancelled or replaced by
// a newer one, while it waited for its models.
var errDeployOver = errors.New("the deployment ended while its models were downloading")

// modelPoll is how often a waiting deploy looks.
var modelPoll = 2 * time.Second

// mount gets a service's models onto the machine it runs on and mounts them
// in wp, waiting for as long as they take to download. deployment is the one
// that waits, or Nil. say writes a line to its log.
func (s *ModelService) mount(ctx context.Context, svc *db.Service, wp *appk8s.WorkloadParams, deployment uuid.UUID, say func(string)) error {
	attached, node, err := s.plan(ctx, svc, wp)
	if err != nil || len(attached) == 0 {
		return err
	}
	var project db.Project
	if err := s.db.WithContext(ctx).First(&project, "id = ?", svc.ProjectID).Error; err != nil {
		return err
	}
	said := map[uuid.UUID]int64{}
	for i := range attached {
		m := &attached[i].Model
		c, err := s.begin(ctx, m, &project, node)
		if err != nil {
			return fmt.Errorf("model %s: %w", m.Name, err)
		}
		if c.Status == db.ModelReady {
			say(fmt.Sprintf("Model %s is on %s", m.Name, node.Name))
		} else {
			say(fmt.Sprintf("Downloading %s to %s", m.Name, node.Name))
		}
		for deadline := time.Now().Add(appk8s.ModelDownloadDeadline + modelStartGrace); c.Status == db.ModelDownloading; {
			if time.Now().After(deadline) {
				return fmt.Errorf("model %s: the download took too long", m.Name)
			}
			if over, err := s.deployOver(ctx, svc.ID, deployment); err != nil || over {
				return errors.Join(err, errDeployOver)
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(modelPoll):
			}
			// Another waiter, or the reconciler, may have moved it on.
			if err := s.db.WithContext(ctx).First(c, "id = ?", c.ID).Error; err != nil {
				return fmt.Errorf("model %s: its download was removed", m.Name)
			}
			if err := s.advance(ctx, c); err != nil {
				log.Printf("models: %s: %v", m.Name, err)
			}
			if tenth := c.BytesTotal / 10; tenth > 0 && c.BytesDone-said[c.ID] >= tenth && c.Status == db.ModelDownloading {
				said[c.ID] = c.BytesDone
				say(fmt.Sprintf("Downloading %s: %s of %s", m.Name, bytesText(c.BytesDone), bytesText(c.BytesTotal)))
			}
			if c.Status == db.ModelReady {
				say(fmt.Sprintf("Downloaded %s, %s, and checked it", m.Name, bytesText(c.BytesTotal)))
				if c.Message != "" {
					say("Warning: " + c.Message)
				}
			}
		}
		if c.Status == db.ModelFailed {
			return fmt.Errorf("model %s: %s", m.Name, c.Message)
		}
		s.db.WithContext(ctx).Model(&db.ModelCopy{}).Where("id = ?", c.ID).Update("last_used_at", time.Now())
		wp.VolumeMounts = append(wp.VolumeMounts, appk8s.VolumeAttachment{PVCName: c.ClaimName, MountPath: attached[i].MountPath, ReadOnly: true})
	}
	if over, err := s.deployOver(ctx, svc.ID, deployment); err != nil || over {
		return errors.Join(err, errDeployOver)
	}
	return s.record(ctx, deployment, attached)
}

// plan is the models a service uses and the machine to have them on.
func (s *ModelService) plan(ctx context.Context, svc *db.Service, wp *appk8s.WorkloadParams) ([]AttachedModel, PlacementNode, error) {
	attached, err := s.ForService(ctx, svc.ID)
	if err != nil || len(attached) == 0 {
		return nil, PlacementNode{}, err
	}
	levels, err := levelsFor(ctx, s.db, svc.ProjectID)
	if err != nil {
		return nil, PlacementNode{}, err
	}
	for _, a := range attached {
		if _, ok := levels[a.Model.ProjectID]; !ok {
			return nil, PlacementNode{}, fmt.Errorf("the model %s belongs to %s, a level below this one", a.Model.Name, levelName(a.Model.Project))
		}
	}
	claims := make([]string, len(wp.VolumeMounts))
	for i, v := range wp.VolumeMounts {
		claims[i] = v.PVCName
	}
	node, err := s.chooseNode(ctx, svc, attached, claims)
	return attached, node, err
}

// mountReady is mount for what cannot wait: it mounts the models if they are
// all there, and reports whether they were.
func (s *ModelService) mountReady(ctx context.Context, svc *db.Service, wp *appk8s.WorkloadParams) (bool, error) {
	attached, node, err := s.plan(ctx, svc, wp)
	if err != nil || len(attached) == 0 {
		return err == nil, err
	}
	var mounts []appk8s.VolumeAttachment
	for _, a := range attached {
		var c db.ModelCopy
		err := s.db.WithContext(ctx).Where("model_id = ? AND spec_hash = ? AND project_id = ? AND node_id = ? AND status = ?",
			a.Model.ID, a.Model.SpecHash, svc.ProjectID, node.ID, db.ModelReady).First(&c).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		st, err := appk8s.GetVolumePVCStatus(ctx, s.k8s, c.ClaimName, wp.Namespace)
		if err != nil || !st.Exists {
			return false, err
		}
		mounts = append(mounts, appk8s.VolumeAttachment{PVCName: c.ClaimName, MountPath: a.MountPath, ReadOnly: true})
	}
	wp.VolumeMounts = append(wp.VolumeMounts, mounts...)
	return true, nil
}

// deployOver reports whether a waiting deployment has nothing to wait for any
// more: it was cancelled, or a newer one is under way.
func (s *ModelService) deployOver(ctx context.Context, serviceID, deployment uuid.UUID) (bool, error) {
	if deployment == uuid.Nil {
		return false, nil
	}
	var d db.Deployment
	if err := s.db.WithContext(ctx).Select("id", "status", "created_at").First(&d, "id = ?", deployment).Error; err != nil {
		return false, err
	}
	if d.Status == db.DeploymentFailed {
		return true, nil
	}
	var newer int64
	if err := s.db.WithContext(ctx).Model(&db.Deployment{}).
		Where("service_id = ? AND created_at > ? AND status IN ?", serviceID, d.CreatedAt, []db.DeploymentStatus{db.DeploymentDeploying, db.DeploymentSuccess}).
		Count(&newer).Error; err != nil || newer == 0 {
		return false, err
	}
	return true, s.db.WithContext(ctx).Model(&db.Deployment{}).Where("id = ?", deployment).Updates(map[string]any{
		"status": db.DeploymentFailed, "log": gorm.Expr("log || ?", "\nA newer deploy replaced this one while its models were downloading."),
	}).Error
}

// DeployedModel is a model as a deployment ran it.
type DeployedModel struct {
	Name     string `json:"name"`
	Source   string `json:"source"`
	Repo     string `json:"repo,omitempty"`
	Revision string `json:"revision,omitempty"`
	Path     string `json:"path"`
	// Spec names the choice of files, which can change at one revision.
	Spec string `json:"spec,omitempty"`
}

func deployedModels(attached []AttachedModel) []DeployedModel {
	out := make([]DeployedModel, len(attached))
	for i, a := range attached {
		out[i] = DeployedModel{Name: a.Model.Name, Source: a.Model.Source, Repo: a.Model.Repo, Revision: a.Model.Revision, Path: a.MountPath, Spec: a.Model.SpecHash}
	}
	return out
}

func (s *ModelService) record(ctx context.Context, deployment uuid.UUID, attached []AttachedModel) error {
	if deployment == uuid.Nil {
		return nil
	}
	b, err := json.Marshal(deployedModels(attached))
	if err != nil {
		return err
	}
	return s.db.WithContext(ctx).Model(&db.Deployment{}).Where("id = ?", deployment).Update("models", string(b)).Error
}

func bytesText(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%d MB", n>>20)
	case n >= 1<<10:
		return fmt.Sprintf("%d KB", n>>10)
	}
	return fmt.Sprintf("%d bytes", n)
}

// errNoModelCluster is a download asked for where there is no cluster.
var errNoModelCluster = huma.Error503ServiceUnavailable("Kubernetes is not configured on this instance")

// Download gets a model onto a machine ahead of a deploy: nodeID, or the one
// with the most memory free.
func (s *ModelService) Download(ctx context.Context, projectID, modelID uuid.UUID, nodeID *uuid.UUID) (*db.ModelCopy, error) {
	if s.k8s == nil {
		return nil, errNoModelCluster
	}
	if err := checkProjectHold(ctx, s.db, projectID); err != nil {
		return nil, err
	}
	m, err := s.Get(ctx, projectID, modelID)
	if err != nil {
		return nil, err
	}
	if err := schedulable(ctx, s.db, projectID, nodeID); err != nil {
		return nil, err
	}
	node, err := s.chooseNode(ctx, &db.Service{ProjectID: projectID, NodeID: nodeID}, []AttachedModel{{Model: m.Model}}, nil)
	if err != nil {
		return nil, badRequest(err)
	}
	var project db.Project
	if err := s.db.WithContext(ctx).First(&project, "id = ?", projectID).Error; err != nil {
		return nil, err
	}
	return s.begin(ctx, &m.Model, &project, node)
}

// Check hashes a model's files again wherever they are, and downloads again
// what is not what it was.
func (s *ModelService) Check(ctx context.Context, projectID, modelID uuid.UUID) (int, error) {
	if s.k8s == nil {
		return 0, errNoModelCluster
	}
	m, err := s.own(ctx, projectID, modelID)
	if err != nil {
		return 0, err
	}
	var copies []db.ModelCopy
	if err := s.db.WithContext(ctx).Preload("Project").
		Where("model_id = ? AND spec_hash = ? AND status = ?", m.ID, m.SpecHash, db.ModelReady).Find(&copies).Error; err != nil {
		return 0, err
	}
	for i := range copies {
		if err := s.restart(ctx, &copies[i], true); err != nil {
			return i, err
		}
		if err := s.advance(ctx, &copies[i]); err != nil {
			return i, err
		}
	}
	return len(copies), nil
}

// StartReconciler follows downloads nobody waits for, and every hour removes
// the copies nothing has run with for a while. It waits for an upgrade of k3s.
func (s *ModelService) StartReconciler(ctx context.Context) {
	tidied := time.Time{}
	for {
		s.k3s.Wait(ctx)
		s.reconcile(ctx)
		s.tellCallers(ctx)
		if time.Since(tidied) > time.Hour {
			tidied = time.Now()
			if err := s.tidy(ctx, time.Now()); err != nil {
				log.Printf("models: tidy: %v", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
}

func (s *ModelService) reconcile(ctx context.Context) {
	var copies []db.ModelCopy
	if err := s.db.WithContext(ctx).Preload("Project").Where("status = ?", db.ModelDownloading).Find(&copies).Error; err != nil {
		log.Printf("models: %v", err)
		return
	}
	for i := range copies {
		if err := s.advance(ctx, &copies[i]); err != nil {
			log.Printf("models: follow the download %s: %v", downloadName(&copies[i]), err)
		}
	}
}

// tidy notes which copies running pods read, and removes those none has read
// for modelIdle. A namespace that cannot be read has nothing removed.
func (s *ModelService) tidy(ctx context.Context, now time.Time) error {
	var copies []db.ModelCopy
	if err := s.db.WithContext(ctx).Preload("Project").Preload("Model").Where("status <> ?", db.ModelDownloading).Find(&copies).Error; err != nil {
		return err
	}
	inUse := map[string]map[string]bool{}
	for i := range copies {
		c := &copies[i]
		ns := c.Project.Slug
		if _, seen := inUse[ns]; !seen {
			used, err := appk8s.ClaimsInUse(ctx, s.k8s, ns)
			if err != nil {
				log.Printf("models: read the pods of %s: %v", ns, err)
			}
			inUse[ns] = used
		}
		switch {
		case inUse[ns] == nil:
		case inUse[ns][c.ClaimName]:
			if err := s.db.WithContext(ctx).Model(&db.ModelCopy{}).Where("id = ?", c.ID).Update("last_used_at", now).Error; err != nil {
				return err
			}
		case now.Sub(c.LastUsedAt) > modelIdle, c.SpecHash != c.Model.SpecHash && now.Sub(c.LastUsedAt) > modelOutdated:
			if err := s.removeCopy(ctx, c); err != nil {
				return err
			}
		}
	}
	return nil
}
