package handler

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	db "github.com/meshploy/packages/db"
	"github.com/meshploy/packages/server/service"
)

// Models are gated on the project, as volumes and config files are: nobody
// hands someone a single model.
func (h *Handler) registerModelRoutes(api huma.API) {
	secured := []map[string][]string{{"bearer": {}}}
	const base = "/api/v1/orgs/{orgId}/projects/{projectId}/models"
	op := func(id, method, path, summary string) huma.Operation {
		return huma.Operation{OperationID: id, Method: method, Path: path, Summary: summary, Tags: []string{"Models"}, Security: secured}
	}
	huma.Register(api, op("list-models", "GET", base, "List the models a project or level has, and those it may use from the levels above"), h.ListModels)
	create := op("create-model", "POST", base, "Add a model: files of a Hugging Face repository, or at https addresses")
	create.DefaultStatus = 201
	huma.Register(api, create, h.CreateModel)
	huma.Register(api, op("lookup-model", "POST", base+"/lookup", "List the files of a Hugging Face repository at a revision"), h.LookupModel)
	huma.Register(api, op("get-model", "GET", base+"/{modelId}", "Get a model, the services using it and the machines it is on"), h.GetModel)
	huma.Register(api, op("update-model", "PATCH", base+"/{modelId}", "Change what a model is made of; services take it at their next deploy"), h.UpdateModel)
	huma.Register(api, op("delete-model", "DELETE", base+"/{modelId}", "Delete a model no service uses, with its files on every machine"), h.DeleteModel)
	huma.Register(api, op("download-model", "POST", base+"/{modelId}/download", "Download a model to a machine ahead of a deploy"), h.DownloadModel)
	huma.Register(api, op("check-model", "POST", base+"/{modelId}/check", "Hash a model's files again on every machine they are on"), h.CheckModel)

	const attached = "/api/v1/orgs/{orgId}/projects/{projectId}/services/{serviceId}/models"
	huma.Register(api, op("list-service-models", "GET", attached, "List the models a service uses"), h.ListServiceModels)
	huma.Register(api, op("attach-model", "PUT", attached+"/{modelId}", "Mount a model in a service, read-only, from its next deploy"), h.AttachModel)
	huma.Register(api, op("detach-model", "DELETE", attached+"/{modelId}", "Take a model out of a service, from its next deploy"), h.DetachModel)
}

type modelFileDTO struct {
	Path           string `json:"path"`
	URL            string `json:"url,omitempty"`
	SizeBytes      int64  `json:"size_bytes" doc:"0 until it is known"`
	SHA256         string `json:"sha256" doc:"Empty until it is known"`
	CheckedAgainst string `json:"checked_against" enum:",publisher,given,first_download" doc:"How the checksum is known"`
}

type modelCopyDTO struct {
	ID         string `json:"id"`
	NodeID     string `json:"node_id"`
	NodeName   string `json:"node_name"`
	LevelID    string `json:"level_id"`
	LevelName  string `json:"level_name"`
	Status     string `json:"status" enum:"downloading,ready,failed"`
	Outdated   bool   `json:"outdated" doc:"It holds the files the model was made of before a change"`
	BytesDone  int64  `json:"bytes_done"`
	BytesTotal int64  `json:"bytes_total"`
	Message    string `json:"message"`
	LastUsedAt string `json:"last_used_at"`
}

type modelDTO struct {
	ID           string              `json:"id"`
	Name         string              `json:"name"`
	Source       string              `json:"source" enum:"huggingface,url"`
	Repo         string              `json:"repo"`
	Revision     string              `json:"revision"`
	CredentialID *string             `json:"credential_id" doc:"The saved token its repository is read with"`
	License      string              `json:"license" doc:"As the repository states it"`
	StorageGB    int                 `json:"storage_gb"`
	SizeBytes    int64               `json:"size_bytes" doc:"What the files add up to, as far as their sizes are known"`
	StackID      *string             `json:"stack_id"`
	ProjectID    string              `json:"project_id" doc:"The project or level it belongs to"`
	LevelName    string              `json:"level_name"`
	Inherited    bool                `json:"inherited" doc:"It belongs to a level above this one"`
	Files        []modelFileDTO      `json:"files"`
	Copies       []modelCopyDTO      `json:"copies"`
	Services     []service.ModelUser `json:"services"`
	CreatedAt    string              `json:"created_at"`
	UpdatedAt    string              `json:"updated_at"`
}

// modelDTOs is models with the services using them and where they are.
func (h *Handler) modelDTOs(ctx context.Context, models []service.UsableModel) ([]modelDTO, error) {
	ids := make([]uuid.UUID, len(models))
	at := map[uuid.UUID]int{}
	out := make([]modelDTO, len(models))
	for i, m := range models {
		ids[i], at[m.ID] = m.ID, i
		d := modelDTO{
			ID: m.ID.String(), Name: m.Name, Source: m.Source, Repo: m.Repo, Revision: m.Revision, License: m.License, StorageGB: m.StorageGB,
			ProjectID: m.ProjectID.String(), LevelName: m.LevelName, Inherited: m.Inherited,
			Files: []modelFileDTO{}, Copies: []modelCopyDTO{}, Services: []service.ModelUser{},
			CreatedAt: m.CreatedAt.Format(time.RFC3339), UpdatedAt: m.UpdatedAt.Format(time.RFC3339),
		}
		if m.StackID != nil {
			id := m.StackID.String()
			d.StackID = &id
		}
		if m.CredentialID != nil {
			id := m.CredentialID.String()
			d.CredentialID = &id
		}
		for _, f := range m.Files {
			d.SizeBytes += f.SizeBytes
			d.Files = append(d.Files, modelFileDTO{Path: f.Path, URL: f.URL, SizeBytes: f.SizeBytes, SHA256: f.SHA256, CheckedAgainst: f.CheckedAgainst})
		}
		out[i] = d
	}
	copies, err := h.svc.Models.Copies(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, c := range copies {
		i := at[c.ModelID]
		out[i].Copies = append(out[i].Copies, copyDTO(c, models[i].SpecHash))
	}
	users, err := h.svc.Models.Users(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, u := range users {
		out[at[u.ModelID]].Services = append(out[at[u.ModelID]].Services, u)
	}
	return out, nil
}

func copyDTO(c db.ModelCopy, spec string) modelCopyDTO {
	return modelCopyDTO{
		ID: c.ID.String(), NodeID: c.NodeID.String(), NodeName: c.Node.Label(), LevelID: c.ProjectID.String(), LevelName: c.Project.EnvName,
		Status: c.Status, Outdated: c.SpecHash != spec, BytesDone: c.BytesDone, BytesTotal: c.BytesTotal, Message: c.Message,
		LastUsedAt: c.LastUsedAt.Format(time.RFC3339),
	}
}

type ModelListInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
}

type ModelListOutput struct {
	Body struct {
		Models []modelDTO `json:"models"`
	}
}

func (h *Handler) ListModels(ctx context.Context, input *ModelListInput) (*ModelListOutput, error) {
	r, err := h.readProject(ctx, input.OrgID, input.ProjectID)
	if err != nil {
		return nil, err
	}
	out := &ModelListOutput{}
	out.Body.Models = []modelDTO{}
	if r.limited() {
		// The project's own lists are not a limited reader's.
		return out, nil
	}
	models, err := h.svc.Models.List(ctx, r.projectID)
	if err != nil {
		return nil, err
	}
	out.Body.Models, err = h.modelDTOs(ctx, models)
	return out, err
}

type ModelIDInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
	ModelID   string `path:"modelId"`
}

type ModelOutput struct {
	Body modelDTO
}

func (h *Handler) GetModel(ctx context.Context, input *ModelIDInput) (*ModelOutput, error) {
	_, _, projectID, _, err := h.checkInside(ctx, input.OrgID, input.ProjectID, db.ActionView)
	if err != nil {
		return nil, err
	}
	modelID, err := parseUUID(input.ModelID)
	if err != nil {
		return nil, huma.Error400BadRequest("invalid model id")
	}
	return h.modelOutput(ctx, projectID, modelID)
}

func (h *Handler) modelOutput(ctx context.Context, projectID, modelID uuid.UUID) (*ModelOutput, error) {
	m, err := h.svc.Models.Get(ctx, projectID, modelID)
	if err != nil {
		return nil, err
	}
	dtos, err := h.modelDTOs(ctx, []service.UsableModel{*m})
	if err != nil {
		return nil, err
	}
	return &ModelOutput{Body: dtos[0]}, nil
}

type ModelFileBody struct {
	Path   string `json:"path" maxLength:"500" doc:"Path inside the model; for a repository, the file's path there"`
	URL    string `json:"url,omitempty" maxLength:"2000" doc:"The file's https address, for a model made of addresses"`
	SHA256 string `json:"sha256,omitempty" maxLength:"64" doc:"The checksum it must have. Without one, a repository's own is used where it lists one, and otherwise the first download's"`
}

type ModelBody struct {
	Name         string          `json:"name" doc:"Small letters, digits and dashes, e.g. auraface"`
	Source       string          `json:"source" enum:"huggingface,url"`
	Repo         string          `json:"repo,omitempty" maxLength:"250" doc:"Hugging Face repository, e.g. fal/AuraFace-v1"`
	Revision     string          `json:"revision,omitempty" maxLength:"200" doc:"Branch, tag or commit; kept as the commit it is now. Default main"`
	Files        []ModelFileBody `json:"files" minItems:"1" maxItems:"200"`
	StorageGB    int             `json:"storage_gb,omitempty" minimum:"0" maximum:"500" doc:"The most the files may take. Default what they add up to, or 1 where that is not known"`
	CredentialID string          `json:"credential_id,omitempty" doc:"The saved token to read a gated or private repository with"`
}

func (b ModelBody) input() (service.ModelInput, error) {
	in := service.ModelInput{Name: b.Name, Source: b.Source, Repo: b.Repo, Revision: b.Revision, StorageGB: b.StorageGB}
	var err error
	if in.CredentialID, err = tokenID(b.CredentialID); err != nil {
		return in, err
	}
	for _, f := range b.Files {
		in.Files = append(in.Files, service.ModelFileInput{Path: f.Path, URL: f.URL, SHA256: f.SHA256})
	}
	return in, nil
}

type CreateModelInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
	Body      ModelBody
}

func (h *Handler) CreateModel(ctx context.Context, input *CreateModelInput) (*ModelOutput, error) {
	_, _, projectID, _, err := h.checkInside(ctx, input.OrgID, input.ProjectID, db.ActionCreate)
	if err != nil {
		return nil, err
	}
	in, err := input.Body.input()
	if err != nil {
		return nil, err
	}
	m, err := h.svc.Models.Create(ctx, projectID, in)
	if err != nil {
		return nil, err
	}
	return h.modelOutput(ctx, projectID, m.ID)
}

type UpdateModelInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
	ModelID   string `path:"modelId"`
	Body      ModelBody
}

func (h *Handler) UpdateModel(ctx context.Context, input *UpdateModelInput) (*ModelOutput, error) {
	_, _, projectID, _, err := h.checkInside(ctx, input.OrgID, input.ProjectID, db.ActionUpdate)
	if err != nil {
		return nil, err
	}
	modelID, err := parseUUID(input.ModelID)
	if err != nil {
		return nil, huma.Error400BadRequest("invalid model id")
	}
	in, err := input.Body.input()
	if err != nil {
		return nil, err
	}
	if _, err := h.svc.Models.Update(ctx, projectID, modelID, in); err != nil {
		return nil, err
	}
	return h.modelOutput(ctx, projectID, modelID)
}

type ModelMessageOutput struct {
	Body struct {
		Message string `json:"message"`
	}
}

func modelMessage(text string) *ModelMessageOutput {
	out := &ModelMessageOutput{}
	out.Body.Message = text
	return out
}

func (h *Handler) DeleteModel(ctx context.Context, input *ModelIDInput) (*ModelMessageOutput, error) {
	_, _, projectID, _, err := h.checkInside(ctx, input.OrgID, input.ProjectID, db.ActionDelete)
	if err != nil {
		return nil, err
	}
	modelID, err := parseUUID(input.ModelID)
	if err != nil {
		return nil, huma.Error400BadRequest("invalid model id")
	}
	if err := h.svc.Models.Delete(ctx, projectID, modelID); err != nil {
		return nil, err
	}
	return modelMessage("model deleted"), nil
}

type LookupModelInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
	Body      struct {
		Repo         string `json:"repo" maxLength:"250" doc:"Hugging Face repository, e.g. fal/AuraFace-v1"`
		Revision     string `json:"revision,omitempty" maxLength:"200" doc:"Branch, tag or commit; default main"`
		CredentialID string `json:"credential_id,omitempty" doc:"The saved token to read a gated or private repository with"`
	}
}

type LookupModelOutput struct {
	Body *service.RepoRevision
}

func (h *Handler) LookupModel(ctx context.Context, input *LookupModelInput) (*LookupModelOutput, error) {
	_, _, projectID, _, err := h.checkInside(ctx, input.OrgID, input.ProjectID, db.ActionCreate)
	if err != nil {
		return nil, err
	}
	token, err := tokenID(input.Body.CredentialID)
	if err != nil {
		return nil, err
	}
	rev, err := h.svc.Models.Lookup(ctx, projectID, input.Body.Repo, input.Body.Revision, token)
	if err != nil {
		var status huma.StatusError
		if errors.As(err, &status) {
			return nil, err
		}
		return nil, huma.Error400BadRequest(err.Error())
	}
	return &LookupModelOutput{Body: rev}, nil
}

type DownloadModelInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
	ModelID   string `path:"modelId"`
	Body      struct {
		NodeID string `json:"node_id,omitempty" doc:"The machine to have it on; default the one with the most memory free"`
	}
}

type ModelCopyOutput struct {
	Body modelCopyDTO
}

func (h *Handler) DownloadModel(ctx context.Context, input *DownloadModelInput) (*ModelCopyOutput, error) {
	_, _, projectID, _, err := h.checkInside(ctx, input.OrgID, input.ProjectID, db.ActionUpdate)
	if err != nil {
		return nil, err
	}
	modelID, err := parseUUID(input.ModelID)
	if err != nil {
		return nil, huma.Error400BadRequest("invalid model id")
	}
	var nodeID *uuid.UUID
	if input.Body.NodeID != "" {
		id, err := parseUUID(input.Body.NodeID)
		if err != nil {
			return nil, huma.Error400BadRequest("invalid node id")
		}
		nodeID = &id
	}
	c, err := h.svc.Models.Download(ctx, projectID, modelID, nodeID)
	if err != nil {
		return nil, err
	}
	return &ModelCopyOutput{Body: copyDTO(*c, c.SpecHash)}, nil
}

type CheckModelOutput struct {
	Body struct {
		Copies int `json:"copies" doc:"How many machines are checking their files"`
	}
}

func (h *Handler) CheckModel(ctx context.Context, input *ModelIDInput) (*CheckModelOutput, error) {
	_, _, projectID, _, err := h.checkInside(ctx, input.OrgID, input.ProjectID, db.ActionUpdate)
	if err != nil {
		return nil, err
	}
	modelID, err := parseUUID(input.ModelID)
	if err != nil {
		return nil, huma.Error400BadRequest("invalid model id")
	}
	out := &CheckModelOutput{}
	out.Body.Copies, err = h.svc.Models.Check(ctx, projectID, modelID)
	return out, err
}

type ServiceModelsInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
	ServiceID string `path:"serviceId"`
}

type serviceModelDTO struct {
	ModelID   string `json:"model_id"`
	Name      string `json:"name"`
	Source    string `json:"source"`
	Repo      string `json:"repo"`
	Revision  string `json:"revision"`
	SizeBytes int64  `json:"size_bytes"`
	MountPath string `json:"mount_path"`
}

type ServiceModelsOutput struct {
	Body struct {
		Models []serviceModelDTO `json:"models"`
		// Deployed is what the last deploy started the service with, which
		// differs from Models after a change until the next one.
		Deployed []service.DeployedModel `json:"deployed" doc:"The models the last successful deploy started the service with"`
	}
}

func (h *Handler) ListServiceModels(ctx context.Context, input *ServiceModelsInput) (*ServiceModelsOutput, error) {
	serviceID, err := parseUUID(input.ServiceID)
	if err != nil {
		return nil, huma.Error400BadRequest("invalid service id")
	}
	if _, _, _, _, err := h.checkAccess(ctx, input.OrgID, input.ServiceID, db.ResourceService, db.ActionView, input.ProjectID); err != nil {
		return nil, err
	}
	attached, err := h.svc.Models.ForService(ctx, serviceID)
	if err != nil {
		return nil, err
	}
	out := &ServiceModelsOutput{}
	out.Body.Models = []serviceModelDTO{}
	out.Body.Deployed = []service.DeployedModel{}
	for _, a := range attached {
		d := serviceModelDTO{ModelID: a.Model.ID.String(), Name: a.Model.Name, Source: a.Model.Source, Repo: a.Model.Repo, Revision: a.Model.Revision, MountPath: a.MountPath}
		for _, f := range a.Model.Files {
			d.SizeBytes += f.SizeBytes
		}
		out.Body.Models = append(out.Body.Models, d)
	}
	deployments, err := h.svc.Deployments.List(ctx, serviceID)
	if err != nil {
		return nil, err
	}
	for _, d := range deployments {
		if d.Status == db.DeploymentSuccess {
			_ = json.Unmarshal([]byte(d.Models), &out.Body.Deployed)
			break
		}
	}
	return out, nil
}

type AttachModelInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
	ServiceID string `path:"serviceId"`
	ModelID   string `path:"modelId"`
	Body      struct {
		MountPath string `json:"mount_path,omitempty" maxLength:"500" doc:"Folder to mount it at; default /models/<name>"`
	}
}

type AttachModelOutput struct {
	Body struct {
		ModelID   string `json:"model_id"`
		ServiceID string `json:"service_id"`
		MountPath string `json:"mount_path"`
	}
}

func (h *Handler) AttachModel(ctx context.Context, input *AttachModelInput) (*AttachModelOutput, error) {
	serviceID, modelID, err := h.serviceModel(ctx, input.OrgID, input.ProjectID, input.ServiceID, input.ModelID)
	if err != nil {
		return nil, err
	}
	at, err := h.svc.Models.Attach(ctx, serviceID, modelID, input.Body.MountPath)
	if err != nil {
		return nil, err
	}
	out := &AttachModelOutput{}
	out.Body.ModelID, out.Body.ServiceID, out.Body.MountPath = at.ModelID.String(), at.ServiceID.String(), at.MountPath
	return out, nil
}

type DetachModelInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
	ServiceID string `path:"serviceId"`
	ModelID   string `path:"modelId"`
}

func (h *Handler) DetachModel(ctx context.Context, input *DetachModelInput) (*ModelMessageOutput, error) {
	serviceID, modelID, err := h.serviceModel(ctx, input.OrgID, input.ProjectID, input.ServiceID, input.ModelID)
	if err != nil {
		return nil, err
	}
	if err := h.svc.Models.Detach(ctx, serviceID, modelID); err != nil {
		return nil, err
	}
	return modelMessage("model detached; the service has it until its next deploy"), nil
}

// serviceModel checks the right to change what a service uses. The model is
// the project's, so the right is the project's too, as for a config file.
func (h *Handler) serviceModel(ctx context.Context, org, project, svc, model string) (serviceID, modelID uuid.UUID, err error) {
	if _, _, _, _, err = h.checkInside(ctx, org, project, db.ActionUpdate); err != nil {
		return
	}
	if serviceID, err = parseUUID(svc); err != nil {
		return serviceID, modelID, huma.Error400BadRequest("invalid service id")
	}
	if modelID, err = parseUUID(model); err != nil {
		return serviceID, modelID, huma.Error400BadRequest("invalid model id")
	}
	return serviceID, modelID, nil
}
