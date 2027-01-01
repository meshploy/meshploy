package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	db "github.com/meshploy/packages/db"
	appk8s "github.com/meshploy/packages/server/k8s"
	"gorm.io/gorm"
	"k8s.io/client-go/kubernetes"
)

// ModelService keeps the models of a project: what each is, which services
// read it, and its copies on the machines those services run on
// (model_copy.go).
type ModelService struct {
	db        *gorm.DB
	k8s       kubernetes.Interface // nil when there is no cluster
	placement *PlacementService
	sandbox   *SandboxService
	hub       *modelHub
	image     string // of the fetcher; empty is this channel's
	// deployments starts again the apps that call a model whose key changed.
	deployments *DeploymentService
	// k3s holds the reconciler while the cluster's k3s is upgraded.
	k3s *K3sHold

	// readLog stands in for reading a download's output, in tests.
	readLog func(ctx context.Context, namespace, job string) string
	// ask stands in for asking a running model, in tests.
	ask func(ctx context.Context, namespace, app string, body []byte) (string, error)
}

// Limits on what one model may hold.
const (
	maxModelFiles     = 200
	maxModelStorageGB = 500
	// maxModelSpec keeps what the fetcher is told within one variable.
	maxModelSpec = 100 << 10
)

var modelName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// modelPath checks a file's path inside its model.
func modelPath(p string) error {
	if p == "" || p == "." || strings.ContainsAny(p, "\\\x00\n") || !filepath.IsLocal(p) || path.Clean(p) != p {
		return fmt.Errorf("%q is not a path inside the model, such as weights/model.onnx", p)
	}
	if strings.HasPrefix(p, ".meshploy") || strings.HasSuffix(p, ".partial") {
		return fmt.Errorf("%q is a name Meshploy keeps for itself", p)
	}
	return nil
}

// ModelFileInput is one file asked for. A repository's file is named by its
// path alone.
type ModelFileInput struct {
	Path   string
	URL    string
	SHA256 string
}

type ModelInput struct {
	Name     string
	Source   string
	Repo     string
	Revision string
	Files    []ModelFileInput
	// StorageGB is the most the files may take. Zero is what they add up to,
	// or 1 where their sizes are not known.
	StorageGB int
	StackID   *uuid.UUID
	// CredentialID is the saved token its repository is read with.
	CredentialID *uuid.UUID
}

// resolve checks in, for projectID, and fills in what the source knows of it.
func (s *ModelService) resolve(ctx context.Context, projectID uuid.UUID, in ModelInput) (*db.Model, error) {
	m := &db.Model{Name: strings.TrimSpace(in.Name), Source: in.Source, StorageGB: in.StorageGB, StackID: in.StackID}
	if !modelName.MatchString(m.Name) {
		return nil, errors.New("a model's name is small letters, digits and dashes, such as auraface")
	}
	if len(in.Files) == 0 {
		return nil, errors.New("choose at least one file")
	}
	if len(in.Files) > maxModelFiles {
		return nil, fmt.Errorf("a model holds at most %d files", maxModelFiles)
	}
	var known map[string]RepoFile
	switch in.Source {
	case db.ModelHuggingFace:
		token, err := s.tokenFor(ctx, projectID, in.CredentialID)
		if err != nil {
			return nil, err
		}
		rev, err := s.hub.lookup(ctx, in.Repo, in.Revision, token)
		if err != nil {
			return nil, err
		}
		if rev.Gated {
			// Its file list is public; its files are not.
			if err := s.hub.mayRead(ctx, rev.Repo, rev.Revision, in.Files[0].Path, token); err != nil {
				return nil, err
			}
		}
		m.CredentialID = in.CredentialID
		m.Repo, m.Revision, m.License = rev.Repo, rev.Revision, rev.License
		known = map[string]RepoFile{}
		for _, f := range rev.Files {
			known[f.Path] = f
		}
	case db.ModelURL:
		if in.CredentialID != nil {
			return nil, errors.New("a saved token is for Hugging Face only: it is not sent to other addresses")
		}
	default:
		return nil, errors.New("a model comes from a Hugging Face repository or from https addresses")
	}

	var total int64
	for _, f := range in.Files {
		f.Path = strings.TrimSpace(f.Path)
		if err := modelPath(f.Path); err != nil {
			return nil, err
		}
		for _, have := range m.Files {
			if have.Path == f.Path {
				return nil, fmt.Errorf("%s is listed twice", f.Path)
			}
			if strings.HasPrefix(have.Path, f.Path+"/") || strings.HasPrefix(f.Path, have.Path+"/") {
				return nil, fmt.Errorf("%s and %s cannot both be files", have.Path, f.Path)
			}
		}
		file := db.ModelFile{Path: f.Path, SHA256: strings.ToLower(strings.TrimSpace(f.SHA256))}
		if file.SHA256 != "" {
			if !sha256Hex.MatchString(file.SHA256) {
				return nil, fmt.Errorf("%s: a SHA-256 is 64 letters and digits", f.Path)
			}
			file.CheckedAgainst = db.ChecksumGiven
		}
		if known != nil {
			listed, ok := known[f.Path]
			if !ok {
				return nil, fmt.Errorf("%s has no %s at %s", m.Repo, f.Path, m.Revision[:8])
			}
			file.SizeBytes = listed.Size
			if listed.SHA256 != "" {
				if file.SHA256 != "" && file.SHA256 != listed.SHA256 {
					return nil, fmt.Errorf("%s: Hugging Face lists another SHA-256 for it, %s", f.Path, listed.SHA256)
				}
				file.SHA256, file.CheckedAgainst = listed.SHA256, db.ChecksumPublisher
			}
		} else {
			u, err := url.Parse(strings.TrimSpace(f.URL))
			if err != nil || u.Scheme != "https" || u.Host == "" {
				return nil, fmt.Errorf("%s: its address must start with https://", f.Path)
			}
			if u.User != nil {
				return nil, fmt.Errorf("%s: its address cannot carry a name or a password", f.Path)
			}
			file.URL = db.EncryptedString(u.String())
		}
		total += file.SizeBytes
		m.Files = append(m.Files, file)
	}
	slices.SortFunc(m.Files, func(a, b db.ModelFile) int { return strings.Compare(a.Path, b.Path) })

	needs := int((total + 1<<30 - 1) >> 30)
	if m.StorageGB == 0 {
		m.StorageGB = max(needs, 1)
	}
	if m.StorageGB < needs {
		return nil, fmt.Errorf("the files are %d GB together, more than the %d GB they may take", needs, m.StorageGB)
	}
	if m.StorageGB < 0 || m.StorageGB > maxModelStorageGB {
		return nil, fmt.Errorf("a model takes between 1 and %d GB", maxModelStorageGB)
	}
	m.SpecHash = specHash(m)
	if len(s.fetchSpec(m, false)) > maxModelSpec {
		return nil, errors.New("the files' names and addresses are too long together: split the model in two")
	}
	return m, nil
}

// specHash names a choice of files. What a first download finds out later is
// not part of it, so finding it out makes no copy stale.
func specHash(m *db.Model) string {
	parts := []string{m.Source, m.Repo, m.Revision}
	for _, f := range m.Files {
		parts = append(parts, f.Path, string(f.URL), f.SHA256)
	}
	b, _ := json.Marshal(parts)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])[:24]
}

// Lookup lists a repository's files, for choosing among them.
func (s *ModelService) Lookup(ctx context.Context, projectID uuid.UUID, repo, revision string, credentialID *uuid.UUID) (*RepoRevision, error) {
	token, err := s.tokenFor(ctx, projectID, credentialID)
	if err != nil {
		return nil, err
	}
	return s.hub.lookup(ctx, repo, revision, token)
}

func (s *ModelService) Create(ctx context.Context, projectID uuid.UUID, in ModelInput) (*db.Model, error) {
	m, err := s.resolve(ctx, projectID, in)
	if err != nil {
		return nil, badRequest(err)
	}
	m.ProjectID = projectID
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := nameFree(tx, projectID, uuid.Nil, m.Name); err != nil {
			return err
		}
		if err := checkProjectQuota(ctx, tx, projectID, QuotaVolume, m.StorageGB); err != nil {
			return err
		}
		return tx.Create(m).Error
	})
	if err != nil {
		return nil, err
	}
	return m, nil
}

func nameFree(tx *gorm.DB, projectID, except uuid.UUID, name string) error {
	var n int64
	if err := tx.Model(&db.Model{}).Where("project_id = ? AND name = ? AND id <> ?", projectID, name, except).Count(&n).Error; err != nil {
		return err
	}
	if n > 0 {
		return huma.Error409Conflict("this project already has a model named " + name)
	}
	return nil
}

func badRequest(err error) error {
	var status huma.StatusError
	if err == nil || errors.As(err, &status) {
		return err
	}
	return huma.Error400BadRequest(err.Error())
}

// Update replaces what a model is made of. Services take the new files when
// they next start; until then they keep reading the old ones, which stay.
func (s *ModelService) Update(ctx context.Context, projectID, modelID uuid.UUID, in ModelInput) (*db.Model, error) {
	old, err := s.own(ctx, projectID, modelID)
	if err != nil {
		return nil, err
	}
	m, err := s.resolve(ctx, projectID, in)
	if err != nil {
		return nil, badRequest(err)
	}
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := nameFree(tx, projectID, modelID, m.Name); err != nil {
			return err
		}
		more := m.StorageGB - old.StorageGB
		if m.SpecHash != old.SpecHash {
			// The copies of what it was stay until nothing runs with them, and
			// are counted beside what it is now.
			var before int64
			if err := tx.Model(&db.ModelCopy{}).Where("model_id = ? AND spec_hash = ?", modelID, old.SpecHash).Count(&before).Error; err != nil {
				return err
			}
			if before > 0 {
				more = m.StorageGB
			}
		}
		if more > 0 {
			if err := checkProjectQuota(ctx, tx, projectID, QuotaVolume, more); err != nil {
				return err
			}
		}
		if err := tx.Model(old).Select("name", "source", "repo", "revision", "license", "credential_id", "storage_gb", "spec_hash").Updates(m).Error; err != nil {
			return err
		}
		if m.SpecHash == old.SpecHash {
			return nil // keep what earlier downloads found out
		}
		if err := tx.Where("model_id = ?", modelID).Delete(&db.ModelFile{}).Error; err != nil {
			return err
		}
		for i := range m.Files {
			m.Files[i].ModelID = modelID
		}
		return tx.Create(&m.Files).Error
	})
	if err != nil {
		return nil, err
	}
	return s.own(ctx, projectID, modelID)
}

// own is a model of projectID itself.
func (s *ModelService) own(ctx context.Context, projectID, modelID uuid.UUID) (*db.Model, error) {
	var m db.Model
	err := s.db.WithContext(ctx).Preload("Files", byPath).First(&m, "id = ? AND project_id = ?", modelID, projectID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, huma.Error404NotFound("model not found")
	}
	return &m, err
}

func byPath(tx *gorm.DB) *gorm.DB { return tx.Order("path") }

// Delete removes a model no service uses, with its files on every machine.
func (s *ModelService) Delete(ctx context.Context, projectID, modelID uuid.UUID) error {
	if _, err := s.own(ctx, projectID, modelID); err != nil {
		return err
	}
	users, err := s.Users(ctx, []uuid.UUID{modelID})
	if err != nil {
		return err
	}
	if len(users) > 0 {
		names := make([]string, len(users))
		for i, u := range users {
			names[i] = u.in()
		}
		return huma.Error409Conflict("the model is still used by " + strings.Join(names, ", ") + ": detach it there first")
	}
	var copies []db.ModelCopy
	if err := s.db.WithContext(ctx).Preload("Project").Where("model_id = ?", modelID).Find(&copies).Error; err != nil {
		return err
	}
	for i := range copies {
		if err := s.removeCopy(ctx, &copies[i]); err != nil {
			return err
		}
	}
	return s.db.WithContext(ctx).Delete(&db.Model{}, "id = ?", modelID).Error
}

// ModelUser is a service that uses a model.
type ModelUser struct {
	ModelID     uuid.UUID `json:"model_id"`
	ServiceID   uuid.UUID `json:"service_id"`
	ServiceName string    `json:"service_name"`
	LevelID     uuid.UUID `json:"level_id"`
	LevelName   string    `json:"level_name"`
	MountPath   string    `json:"mount_path"`
}

func (u ModelUser) in() string {
	if u.LevelName == "" {
		return u.ServiceName
	}
	return u.ServiceName + " in " + u.LevelName
}

// Users is the services using each of models, in any level.
func (s *ModelService) Users(ctx context.Context, models []uuid.UUID) ([]ModelUser, error) {
	out := []ModelUser{}
	if len(models) == 0 {
		return out, nil
	}
	err := s.db.WithContext(ctx).Model(&db.ServiceModel{}).
		Select("service_models.model_id, services.id AS service_id, services.name AS service_name, projects.id AS level_id, projects.env_name AS level_name, service_models.mount_path").
		Joins("JOIN services ON services.id = service_models.service_id").
		Joins("JOIN projects ON projects.id = services.project_id").
		Where("service_models.model_id IN ?", models).
		Order("projects.env_level, services.name").Scan(&out).Error
	return out, err
}

// levelsFor is the levels whose models a service in projectID may use: its
// own, and those above it. Never one below, which would be production running
// what staging is still trying.
func levelsFor(ctx context.Context, tx *gorm.DB, projectID uuid.UUID) (map[uuid.UUID]db.Project, error) {
	var here db.Project
	if err := tx.WithContext(ctx).First(&here, "id = ?", projectID).Error; err != nil {
		return nil, err
	}
	out := map[uuid.UUID]db.Project{here.ID: here}
	if here.ParentProjectID == nil {
		return out, nil
	}
	top := here.EnvLevel
	if here.PreviewOf != nil {
		var base db.Project
		if err := tx.WithContext(ctx).First(&base, "id = ?", *here.PreviewOf).Error; err != nil {
			return nil, err
		}
		top = base.EnvLevel + 1
	}
	var above []db.Project
	if err := tx.WithContext(ctx).
		Where("(id = ? OR parent_project_id = ?) AND preview_of IS NULL AND env_level < ?", *here.ParentProjectID, *here.ParentProjectID, top).
		Find(&above).Error; err != nil {
		return nil, err
	}
	for _, p := range above {
		out[p.ID] = p
	}
	return out, nil
}

// UsableModel is a model as a level sees it.
type UsableModel struct {
	db.Model
	// LevelName is the level it belongs to when that is one above.
	LevelName string
	Inherited bool
}

// List is the models a level has and those it may use from above.
func (s *ModelService) List(ctx context.Context, projectID uuid.UUID) ([]UsableModel, error) {
	levels, err := levelsFor(ctx, s.db, projectID)
	if err != nil {
		return nil, err
	}
	ids := make([]uuid.UUID, 0, len(levels))
	for id := range levels {
		ids = append(ids, id)
	}
	var rows []db.Model
	if err := s.db.WithContext(ctx).Preload("Files", byPath).Where("project_id IN ?", ids).Order("name").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]UsableModel, len(rows))
	for i, m := range rows {
		out[i] = UsableModel{Model: m, Inherited: m.ProjectID != projectID, LevelName: levelName(levels[m.ProjectID])}
	}
	return out, nil
}

func levelName(p db.Project) string {
	if p.ParentProjectID == nil {
		return "production"
	}
	return p.EnvName
}

// Get is a model a level may use.
func (s *ModelService) Get(ctx context.Context, projectID, modelID uuid.UUID) (*UsableModel, error) {
	list, err := s.List(ctx, projectID)
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].ID == modelID {
			return &list[i], nil
		}
	}
	return nil, huma.Error404NotFound("model not found")
}

// Copies is where each of models has its files.
func (s *ModelService) Copies(ctx context.Context, models []uuid.UUID) ([]db.ModelCopy, error) {
	copies := []db.ModelCopy{}
	if len(models) == 0 {
		return copies, nil
	}
	err := s.db.WithContext(ctx).Preload("Node").Preload("Project").Where("model_id IN ?", models).Order("created_at").Find(&copies).Error
	return copies, err
}

// DefaultModelPath is where a model is mounted unless told otherwise.
func DefaultModelPath(name string) string { return "/models/" + name }

// Attach mounts a model in a service, or moves it to another path. The
// service has it once it next starts: its files may have to be downloaded
// first, and what runs now keeps running until they are there.
func (s *ModelService) Attach(ctx context.Context, serviceID, modelID uuid.UUID, mountPath string) (*db.ServiceModel, error) {
	var svc db.Service
	if err := s.db.WithContext(ctx).First(&svc, "id = ?", serviceID).Error; err != nil {
		return nil, huma.Error404NotFound("service not found")
	}
	m, err := s.Get(ctx, svc.ProjectID, modelID)
	if err != nil {
		return nil, err
	}
	if svc.Type != db.ServiceTypeApplication {
		return nil, huma.Error400BadRequest("a model can only be used by an app")
	}
	if mountPath = strings.TrimSpace(mountPath); mountPath == "" {
		mountPath = DefaultModelPath(m.Name)
	}
	if err := s.checkMount(ctx, serviceID, modelID, mountPath); err != nil {
		return nil, badRequest(err)
	}
	at := db.ServiceModel{ServiceID: serviceID, ModelID: modelID}
	err = s.db.WithContext(ctx).Where(&at).Assign(db.ServiceModel{MountPath: mountPath}).FirstOrCreate(&at).Error
	return &at, err
}

// within reports whether p is dir or inside it.
func within(p, dir string) bool {
	return p == dir || strings.HasPrefix(p, strings.TrimSuffix(dir, "/")+"/")
}

// checkMount refuses a path the container could not start with: one that is
// not a folder of its own, or that meets something else mounted there.
func (s *ModelService) checkMount(ctx context.Context, serviceID, modelID uuid.UUID, p string) error {
	if !strings.HasPrefix(p, "/") || path.Clean(p) != p || p == "/" {
		return errors.New("the path must be a full path to a folder, such as /models/auraface")
	}
	for _, system := range []string{"/proc", "/sys", "/dev", "/etc", "/bin", "/sbin", "/lib", "/lib64"} {
		if within(p, system) {
			return fmt.Errorf("%s belongs to the system: choose another folder", system)
		}
	}
	tx := s.db.WithContext(ctx)
	var volumes, models, files []string
	if err := tx.Model(&db.VolumeMount{}).Where("service_id = ?", serviceID).Pluck("mount_path", &volumes).Error; err != nil {
		return err
	}
	if err := tx.Model(&db.ServiceModel{}).Where("service_id = ? AND model_id <> ?", serviceID, modelID).Pluck("mount_path", &models).Error; err != nil {
		return err
	}
	if err := tx.Model(&db.ConfigFile{}).Where("id IN (?)", tx.Model(&db.ServiceConfigFile{}).Select("config_file_id").Where("service_id = ?", serviceID)).
		Pluck("path", &files).Error; err != nil {
		return err
	}
	for _, other := range volumes {
		if within(p, other) || within(other, p) {
			return fmt.Errorf("a volume is mounted at %s", other)
		}
	}
	for _, other := range models {
		if within(p, other) || within(other, p) {
			return fmt.Errorf("another model is mounted at %s", other)
		}
	}
	for _, other := range files {
		if within(other, p) {
			return fmt.Errorf("the config file %s would be inside it, and a model's folder cannot be written to", other)
		}
	}
	return nil
}

// modelAt is where a service mounts a model that meets a path, or "".
func modelAt(ctx context.Context, gdb *gorm.DB, serviceID uuid.UUID, meets func(string) bool) (string, error) {
	var paths []string
	err := gdb.WithContext(ctx).Model(&db.ServiceModel{}).Where("service_id = ?", serviceID).Pluck("mount_path", &paths).Error
	if at := slices.IndexFunc(paths, meets); at >= 0 {
		return paths[at], err
	}
	return "", err
}

// Detach takes a model out of a service from its next start on.
func (s *ModelService) Detach(ctx context.Context, serviceID, modelID uuid.UUID) error {
	res := s.db.WithContext(ctx).Where("service_id = ? AND model_id = ?", serviceID, modelID).Delete(&db.ServiceModel{})
	if res.Error == nil && res.RowsAffected == 0 {
		return huma.Error404NotFound("the service does not use this model")
	}
	return res.Error
}

// AttachedModel is a model a service uses, and where.
type AttachedModel struct {
	Model     db.Model
	MountPath string
}

// ForService is the models a service uses, in path order.
func (s *ModelService) ForService(ctx context.Context, serviceID uuid.UUID) ([]AttachedModel, error) {
	var rows []db.ServiceModel
	if err := s.db.WithContext(ctx).Preload("Model.Files", byPath).Preload("Model.Project").
		Where("service_id = ?", serviceID).Order("mount_path").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]AttachedModel, len(rows))
	for i, r := range rows {
		out[i] = AttachedModel{Model: r.Model, MountPath: r.MountPath}
	}
	return out, nil
}

// copyAttachedModels gives dst the models src uses, in place of its own. A
// model dst's level may not use, being a lower level's, is copied into it.
func copyAttachedModels(ctx context.Context, tx *gorm.DB, src uuid.UUID, dst *db.Service) error {
	tx = tx.WithContext(ctx)
	if err := tx.Where("service_id = ?", dst.ID).Delete(&db.ServiceModel{}).Error; err != nil {
		return err
	}
	var rows []db.ServiceModel
	if err := tx.Preload("Model.Files").Where("service_id = ?", src).Find(&rows).Error; err != nil || len(rows) == 0 {
		return err
	}
	levels, err := levelsFor(ctx, tx, dst.ProjectID)
	if err != nil {
		return err
	}
	for _, r := range rows {
		id := r.ModelID
		if _, ok := levels[r.Model.ProjectID]; !ok {
			if id, err = modelInto(ctx, tx, r.Model, dst.ProjectID); err != nil {
				return err
			}
		}
		if err := tx.Create(&db.ServiceModel{ServiceID: dst.ID, ModelID: id, MountPath: r.MountPath}).Error; err != nil {
			return err
		}
	}
	return nil
}

// modelInto is m in another level: the one of its name there, or a copy.
func modelInto(ctx context.Context, tx *gorm.DB, m db.Model, projectID uuid.UUID) (uuid.UUID, error) {
	var there []db.Model
	if err := tx.Where("project_id = ? AND name = ?", projectID, m.Name).Find(&there).Error; err != nil {
		return uuid.Nil, err
	}
	if len(there) > 0 {
		return there[0].ID, nil
	}
	if err := checkProjectQuota(ctx, tx, projectID, QuotaVolume, m.StorageGB); err != nil {
		return uuid.Nil, err
	}
	files := make([]db.ModelFile, len(m.Files))
	for i, f := range m.Files {
		f.Base, f.ModelID = db.Base{}, uuid.Nil
		files[i] = f
	}
	m.Base, m.ProjectID, m.StackID, m.Files, m.Project = db.Base{}, projectID, nil, files, db.Project{}
	err := tx.Create(&m).Error
	return m.ID, err
}

// refuseModelsUsedBelow says why a level cannot go: a service in another
// level, other than its own previews, uses a model that is this level's.
func refuseModelsUsedBelow(ctx context.Context, gdb *gorm.DB, levelID uuid.UUID) error {
	var uses []struct{ Model, Service, Level string }
	if err := gdb.WithContext(ctx).Model(&db.ServiceModel{}).
		Select("models.name AS model, services.name AS service, projects.env_name AS level").
		Joins("JOIN models ON models.id = service_models.model_id").
		Joins("JOIN services ON services.id = service_models.service_id").
		Joins("JOIN projects ON projects.id = services.project_id").
		Where("models.project_id = ? AND projects.id <> ? AND projects.preview_of IS DISTINCT FROM ?", levelID, levelID, levelID).
		Order("models.name").Scan(&uses).Error; err != nil || len(uses) == 0 {
		return err
	}
	return huma.Error409Conflict(fmt.Sprintf("the model %s belongs to this level and %s in %s uses it: detach it there first",
		uses[0].Model, uses[0].Service, uses[0].Level))
}

// modelDifferences notes where two copies of a service, in two levels, read
// different files under one model name.
func (s *ModelService) modelDifferences(ctx context.Context, from, to uuid.UUID) ([]string, error) {
	a, err := s.ForService(ctx, from)
	if err != nil {
		return nil, err
	}
	b, err := s.ForService(ctx, to)
	if err != nil {
		return nil, err
	}
	notes := []string{}
	for _, x := range a {
		at := slices.IndexFunc(b, func(y AttachedModel) bool { return y.Model.Name == x.Model.Name })
		switch {
		case at < 0:
			notes = append(notes, x.Model.Name+" is not used there yet")
		case b[at].Model.SpecHash != x.Model.SpecHash:
			notes = append(notes, x.Model.Name+" is at another revision there")
		}
	}
	return notes, nil
}

// removeCopy takes a copy's files off its machine and forgets it. A pod that
// still reads them keeps them until it stops.
func (s *ModelService) removeCopy(ctx context.Context, c *db.ModelCopy) error {
	if s.k8s != nil && c.Project.Slug != "" {
		if err := appk8s.DeleteModelDownload(ctx, s.k8s, c.Project.Slug, downloadName(c)); err != nil {
			return err
		}
		if err := appk8s.DeleteVolumePVC(ctx, s.k8s, c.ClaimName, c.Project.Slug); err != nil {
			return err
		}
	}
	return s.db.WithContext(ctx).Delete(&db.ModelCopy{}, "id = ?", c.ID).Error
}

// modelIdle is how long a copy nothing runs with is kept: long enough that a
// rollback, or a service stopped for the weekend, finds it there.
const modelIdle = 7 * 24 * time.Hour

// modelOutdated is how long a copy of what a model was made of before a change
// is kept once nothing runs with it. No deploy, a rollback included, starts
// with it again.
const modelOutdated = time.Hour

// RunsCode reports whether loading a model's file can run code that was put in
// it: Python's pickle format, by the names it goes under. Other kinds of .bin
// file are only read.
func RunsCode(p string) bool {
	name := strings.ToLower(path.Base(p))
	switch path.Ext(name) {
	case ".pt", ".pth", ".ckpt", ".pkl", ".pickle", ".joblib", ".dill":
		return true
	case ".bin":
		return pickledBin.MatchString(name)
	}
	return false
}

var pickledBin = regexp.MustCompile(`^(diffusion_)?(pytorch|adapter|training|optimizer|scheduler)`)
