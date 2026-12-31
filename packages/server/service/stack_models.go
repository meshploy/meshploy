package service

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	meshdb "github.com/meshploy/packages/db"
)

// The models, the ready check and the request limit of a stack's service, under its x-meshploy.
// A file that says nothing of one leaves what the service has alone.

// meshployModel is a model a service uses. With files it is made, or brought
// in line; with a name alone it is one the project already has.
type meshployModel struct {
	Name        string `json:"name"`
	HuggingFace string `json:"huggingface"`
	// Revision is a commit, so that applying a file again gives the same files.
	Revision string `json:"revision"`
	Files    []struct {
		Path   string `json:"path"`
		URL    string `json:"url"`
		SHA256 string `json:"sha256"`
	} `json:"files"`
	Mount     string `json:"mount"`
	Token     string `json:"token"` // the name of a saved token
	StorageGB int    `json:"storage_gb"`
}

type meshployReady struct {
	Path      string `json:"path"`
	Port      int    `json:"port"`
	StartSecs int    `json:"start_secs"`
	LivePath  string `json:"live_path"`
}

// meshployLimit is how many requests an app takes at once.
type meshployLimit struct {
	AtOnce   int `json:"at_once"`
	Waiting  int `json:"waiting"`
	WaitSecs int `json:"wait_secs"`
}

// setRequestLimit writes the file's request limit. The proxy applies it, so it
// rolls nothing out.
func (s *StackService) setRequestLimit(ctx context.Context, svc *meshdb.Service, limit *meshployLimit) error {
	if limit == nil {
		return nil
	}
	updates, err := requestLimitUpdates(*svc, UpdateWorkloadInput{
		MaxConcurrent: &limit.AtOnce, MaxWaiting: &limit.Waiting, MaxWaitSecs: &limit.WaitSecs,
	})
	if err != nil {
		return err
	}
	if svc.MaxConcurrent == updates["max_concurrent"] && svc.MaxWaiting == updates["max_waiting"] && svc.MaxWaitSecs == updates["max_wait_secs"] {
		return nil
	}
	if err := s.db.WithContext(ctx).Model(&meshdb.Service{}).Where("id = ?", svc.ID).Updates(updates).Error; err != nil {
		return err
	}
	return meshdb.EdgeChanged(s.db.WithContext(ctx), meshdb.EdgeRoutes)
}

// syncExtras gives an app the ready check, the request limit and the models of its x-meshploy,
// and reports whether it has to be rolled out for them.
func (s *StackService) syncExtras(ctx context.Context, stack meshdb.Stack, svc *meshdb.Service, ext *meshployExt) (bool, error) {
	if ext == nil {
		ext = &meshployExt{}
	}
	ready, err := s.setReadyCheck(ctx, svc, ext.Ready)
	if err != nil {
		return false, err
	}
	if err := s.setRequestLimit(ctx, svc, ext.Limit); err != nil {
		return false, err
	}
	models, err := s.syncModels(ctx, stack, svc.ID, ext.Models)
	return ready || models, err
}

// setReadyCheck writes the file's ready check and reports whether it differs
// from the one the service had.
func (s *StackService) setReadyCheck(ctx context.Context, svc *meshdb.Service, ready *meshployReady) (bool, error) {
	if ready == nil {
		return false, nil
	}
	updates, err := readyCheckUpdates(*svc, UpdateWorkloadInput{
		ReadyPath: &ready.Path, ReadyPort: &ready.Port, ReadyStartSecs: &ready.StartSecs, LivePath: &ready.LivePath,
	})
	if err != nil {
		return false, err
	}
	if svc.ReadyPath == updates["ready_path"] && svc.ReadyPort == updates["ready_port"] &&
		int(svc.ReadyStartSecs) == updates["ready_start_secs"] && svc.LivePath == updates["live_path"] {
		return false, nil
	}
	return true, s.db.WithContext(ctx).Model(&meshdb.Service{}).Where("id = ?", svc.ID).Updates(updates).Error
}

// syncModels gives a service the models its file names, and reports whether
// they differ from those it was last deployed with. A model an earlier version
// of the file attached and this one does not name is detached.
func (s *StackService) syncModels(ctx context.Context, stack meshdb.Stack, serviceID uuid.UUID, wanted []meshployModel) (bool, error) {
	if s.models == nil {
		return false, nil
	}
	named := map[uuid.UUID]bool{}
	for _, w := range wanted {
		id, err := s.stackModel(ctx, stack, w)
		if err != nil {
			return false, fmt.Errorf("model %s: %w", w.Name, err)
		}
		if _, err := s.models.Attach(ctx, serviceID, id, w.Mount); err != nil {
			return false, fmt.Errorf("model %s: %w", w.Name, err)
		}
		named[id] = true
	}
	attached, err := s.models.ForService(ctx, serviceID)
	if err != nil {
		return false, err
	}
	kept := attached[:0]
	for _, a := range attached {
		if a.Model.StackID != nil && *a.Model.StackID == stack.ID && !named[a.Model.ID] {
			if err := s.models.Detach(ctx, serviceID, a.Model.ID); err != nil {
				return false, err
			}
			continue
		}
		kept = append(kept, a)
	}

	var last meshdb.Deployment
	err = s.db.WithContext(ctx).Select("id", "models").Where("service_id = ? AND status = ?", serviceID, meshdb.DeploymentSuccess).
		Order("created_at DESC").Limit(1).Find(&last).Error
	if err != nil || last.ID == uuid.Nil {
		return false, err
	}
	var runs []DeployedModel
	if last.Models != "" {
		if err := json.Unmarshal([]byte(last.Models), &runs); err != nil {
			return false, err
		}
	}
	return !slices.Equal(runs, deployedModels(kept)), nil
}

// stackModel is the model a file's entry means, made or changed as it says.
func (s *StackService) stackModel(ctx context.Context, stack meshdb.Stack, w meshployModel) (uuid.UUID, error) {
	usable, err := s.models.List(ctx, stack.ProjectID)
	if err != nil {
		return uuid.Nil, err
	}
	// The level's own comes before one of the same name above it.
	var have *UsableModel
	for i := range usable {
		if usable[i].Name == w.Name && (have == nil || !usable[i].Inherited) {
			have = &usable[i]
		}
	}
	if w.HuggingFace == "" && len(w.Files) == 0 {
		if have == nil {
			return uuid.Nil, fmt.Errorf("the project has no model of this name, and the file does not say where it comes from")
		}
		return have.ID, nil
	}

	in := ModelInput{Name: w.Name, Source: meshdb.ModelURL, Repo: w.HuggingFace, Revision: strings.ToLower(strings.TrimSpace(w.Revision)), StorageGB: w.StorageGB, StackID: &stack.ID}
	for _, f := range w.Files {
		in.Files = append(in.Files, ModelFileInput{Path: f.Path, URL: f.URL, SHA256: f.SHA256})
	}
	if w.Token != "" {
		if in.CredentialID, err = s.tokenNamed(ctx, stack.ProjectID, w.Token); err != nil {
			return uuid.Nil, err
		}
	}
	if w.HuggingFace != "" {
		in.Source = meshdb.ModelHuggingFace
		if !commitHash.MatchString(in.Revision) {
			hint := ""
			if rev, err := s.models.Lookup(ctx, stack.ProjectID, w.HuggingFace, w.Revision, in.CredentialID); err == nil {
				hint = ". Today that is " + rev.Revision
			}
			return uuid.Nil, fmt.Errorf("its revision has to be a commit, so that every apply gets the same files%s", hint)
		}
	}
	if have != nil && sameModel(have.Model, in) {
		return have.ID, nil
	}
	if have == nil || have.Inherited {
		m, err := s.models.Create(ctx, stack.ProjectID, in)
		if err != nil {
			return uuid.Nil, err
		}
		return m.ID, nil
	}
	if have.StackID == nil || *have.StackID != stack.ID {
		return uuid.Nil, fmt.Errorf("the project has another model of this name, which this stack did not make: give it another name, or name it alone to use that one")
	}
	m, err := s.models.Update(ctx, stack.ProjectID, have.ID, in)
	if err != nil {
		return uuid.Nil, err
	}
	return m.ID, nil
}

func (s *StackService) tokenNamed(ctx context.Context, projectID uuid.UUID, name string) (*uuid.UUID, error) {
	tokens, err := s.models.Tokens(ctx, projectID)
	if err != nil {
		return nil, err
	}
	for _, t := range tokens {
		if t.Name == name {
			return &t.ID, nil
		}
	}
	return nil, fmt.Errorf("there is no saved token named %q: add it on the project's Models page", name)
}

// sameModel reports whether m is already what in asks for, so applying a file
// again asks the source nothing.
func sameModel(m meshdb.Model, in ModelInput) bool {
	if m.Source != in.Source || len(m.Files) != len(in.Files) || (in.StorageGB != 0 && in.StorageGB != m.StorageGB) {
		return false
	}
	if m.Source == meshdb.ModelHuggingFace && (!strings.EqualFold(m.Repo, in.Repo) || m.Revision != in.Revision) {
		return false
	}
	if (m.CredentialID == nil) != (in.CredentialID == nil) || (m.CredentialID != nil && *m.CredentialID != *in.CredentialID) {
		return false
	}
	files := map[string]meshdb.ModelFile{}
	for _, f := range m.Files {
		files[f.Path] = f
	}
	for _, f := range in.Files {
		have, ok := files[strings.TrimSpace(f.Path)]
		if !ok || (m.Source == meshdb.ModelURL && string(have.URL) != strings.TrimSpace(f.URL)) ||
			(f.SHA256 != "" && !strings.EqualFold(have.SHA256, strings.TrimSpace(f.SHA256))) {
			return false
		}
	}
	return true
}
