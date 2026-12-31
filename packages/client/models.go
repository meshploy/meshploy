package client

import (
	"fmt"
	"net/url"
)

// Model is a project's model files: what they are, who uses them and which
// machines have them.
type Model struct {
	ID        string         `json:"id"`
	Name      string         `json:"name"`
	Source    string         `json:"source"`
	Repo      string         `json:"repo"`
	Revision  string         `json:"revision"`
	License   string         `json:"license"`
	StorageGB int            `json:"storage_gb"`
	SizeBytes int64          `json:"size_bytes"`
	LevelName string         `json:"level_name"`
	Inherited bool           `json:"inherited"`
	Files     []ModelFile    `json:"files"`
	Copies    []ModelCopy    `json:"copies"`
	Services  []ModelService `json:"services"`
	// ServicesElsewhere counts those in levels the caller may not see.
	ServicesElsewhere int        `json:"services_elsewhere,omitempty"`
	APIs              []ModelAPI `json:"apis"`
}

// ModelAPI is an app a model runs as.
type ModelAPI struct {
	ServiceID     string `json:"service_id"`
	Name          string `json:"name"`
	Status        string `json:"status"`
	URL           string `json:"url"`
	Model         string `json:"model"`
	VariableGroup string `json:"variable_group"`
}

type ModelFile struct {
	Path           string `json:"path"`
	URL            string `json:"url,omitempty"`
	SizeBytes      int64  `json:"size_bytes"`
	SHA256         string `json:"sha256"`
	CheckedAgainst string `json:"checked_against"`
	// RunsCode is a file that can run code put in it when it is loaded.
	RunsCode bool `json:"runs_code,omitempty"`
}

type ModelCopy struct {
	ID         string `json:"id"`
	NodeName   string `json:"node_name"`
	LevelName  string `json:"level_name"`
	Status     string `json:"status"`
	Outdated   bool   `json:"outdated"`
	BytesDone  int64  `json:"bytes_done"`
	BytesTotal int64  `json:"bytes_total"`
	Message    string `json:"message"`
}

type ModelService struct {
	ServiceID   string `json:"service_id"`
	ServiceName string `json:"service_name"`
	LevelName   string `json:"level_name"`
	MountPath   string `json:"mount_path"`
}

// ModelRevision is a repository's files at one commit.
type ModelRevision struct {
	Repo     string `json:"repo"`
	Revision string `json:"revision"`
	License  string `json:"license"`
	Gated    bool   `json:"gated"`
	Files    []struct {
		Path   string `json:"path"`
		Size   int64  `json:"size"`
		SHA256 string `json:"sha256,omitempty"`
		// RunsCode is a file that can run code put in it when it is loaded.
		RunsCode bool `json:"runs_code,omitempty"`
	} `json:"files"`
}

type ModelFileBody struct {
	Path   string `json:"path"`
	URL    string `json:"url,omitempty"`
	SHA256 string `json:"sha256,omitempty"`
}

type CreateModelBody struct {
	Name      string          `json:"name"`
	Source    string          `json:"source"`
	Repo      string          `json:"repo,omitempty"`
	Revision  string          `json:"revision,omitempty"`
	Files     []ModelFileBody `json:"files"`
	StorageGB int             `json:"storage_gb,omitempty"`
	// CredentialID is a saved token, for a gated or private repository.
	CredentialID string `json:"credential_id,omitempty"`
}

// ModelToken is a saved Hugging Face token. The token itself never comes back.
type ModelToken struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Account      string `json:"account"`
	EveryProject bool   `json:"every_project"`
}

func modelBase(orgID, projectID string) string {
	return "/api/v1/orgs/" + orgID + "/projects/" + projectID + "/models"
}

func (c *Client) ListModels(orgID, projectID string) ([]Model, error) {
	resp, err := c.do("GET", modelBase(orgID, projectID), nil)
	if err != nil {
		return nil, err
	}
	out, err := decode[struct {
		Models []Model `json:"models"`
	}](resp)
	return out.Models, err
}

// GetModelByName finds a model by its name or ID.
func (c *Client) GetModelByName(orgID, projectID, ref string) (*Model, error) {
	models, err := c.ListModels(orgID, projectID)
	if err != nil {
		return nil, err
	}
	for i := range models {
		if models[i].ID == ref {
			return &models[i], nil
		}
	}
	// A level's own model stands before one of the same name above it.
	var above *Model
	for i := range models {
		if models[i].Name == ref {
			if !models[i].Inherited {
				return &models[i], nil
			}
			above = &models[i]
		}
	}
	if above == nil {
		return nil, fmt.Errorf("model %q not found in project", ref)
	}
	return above, nil
}

// LookupModel lists a repository's files, read with a saved token unless
// credentialID is empty.
func (c *Client) LookupModel(orgID, projectID, repo, revision, credentialID string) (*ModelRevision, error) {
	resp, err := c.do("POST", modelBase(orgID, projectID)+"/lookup", map[string]string{"repo": repo, "revision": revision, "credential_id": credentialID})
	if err != nil {
		return nil, err
	}
	out, err := decode[ModelRevision](resp)
	return &out, err
}

func (c *Client) CreateModel(orgID, projectID string, body CreateModelBody) (*Model, error) {
	resp, err := c.do("POST", modelBase(orgID, projectID), body)
	if err != nil {
		return nil, err
	}
	out, err := decode[Model](resp)
	return &out, err
}

func (c *Client) DeleteModel(orgID, projectID, modelID string) error {
	return c.doNoContent("DELETE", modelBase(orgID, projectID)+"/"+modelID)
}

// DownloadModel gets a model onto a machine now: nodeID, or the one Meshploy
// chooses when it is empty.
func (c *Client) DownloadModel(orgID, projectID, modelID, nodeID string) (*ModelCopy, error) {
	body := map[string]string{}
	if nodeID != "" {
		body["node_id"] = nodeID
	}
	resp, err := c.do("POST", modelBase(orgID, projectID)+"/"+modelID+"/download", body)
	if err != nil {
		return nil, err
	}
	out, err := decode[ModelCopy](resp)
	return &out, err
}

// AttachModel mounts a model in a service and says where.
func (c *Client) AttachModel(orgID, projectID, serviceID, modelID, mountPath string) (string, error) {
	body := map[string]string{}
	if mountPath != "" {
		body["mount_path"] = mountPath
	}
	resp, err := c.do("PUT", "/api/v1/orgs/"+orgID+"/projects/"+projectID+"/services/"+serviceID+"/models/"+modelID, body)
	if err != nil {
		return "", err
	}
	out, err := decode[struct {
		MountPath string `json:"mount_path"`
	}](resp)
	return out.MountPath, err
}

// RunningModel is the app a model runs as, and how other apps call it.
type RunningModel struct {
	ServiceID     string `json:"service_id"`
	Name          string `json:"name"`
	DeploymentID  string `json:"deployment_id"`
	URL           string `json:"url"`
	Model         string `json:"model"`
	VariableGroup string `json:"variable_group"`
}

// RunModel runs a chat model as an API: name and file may be empty.
func (c *Client) RunModel(orgID, projectID, modelID, name, file string) (*RunningModel, error) {
	resp, err := c.do("POST", modelBase(orgID, projectID)+"/"+modelID+"/run", map[string]string{"name": name, "file": file})
	if err != nil {
		return nil, err
	}
	out, err := decode[RunningModel](resp)
	return &out, err
}

// ModelRunCheck is the memory a model run as an API takes, and what is in the
// way of having it.
type ModelRunCheck struct {
	MemoryRequest string `json:"memory_request"`
	MemoryLimit   string `json:"memory_limit"`
	Notes         []struct {
		Message string `json:"message"`
	} `json:"notes"`
}

// CheckRunModel says before RunModel whether a machine has the memory for it.
func (c *Client) CheckRunModel(orgID, projectID, modelID, file string) (*ModelRunCheck, error) {
	resp, err := c.do("GET", modelBase(orgID, projectID)+"/"+modelID+"/run?file="+url.QueryEscape(file), nil)
	if err != nil {
		return nil, err
	}
	out, err := decode[ModelRunCheck](resp)
	return &out, err
}

// ModelAnswer is what a model said to one message.
type ModelAnswer struct {
	Text      string  `json:"text"`
	Tokens    int     `json:"tokens"`
	PerSecond float64 `json:"per_second"`
	Cut       bool    `json:"cut"`
}

// AskModel sends one message to a model a service runs as an API.
func (c *Client) AskModel(orgID, projectID, serviceID, message string) (*ModelAnswer, error) {
	resp, err := c.do("POST", "/api/v1/orgs/"+orgID+"/projects/"+projectID+"/services/"+serviceID+"/ask-model", map[string]string{"message": message})
	if err != nil {
		return nil, err
	}
	out, err := decode[ModelAnswer](resp)
	return &out, err
}

// ModelCaller is an app or a job that has a model's key from its variable
// group.
type ModelCaller struct {
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Level     string `json:"level"`
	Restarted bool   `json:"restarted"`
}

// ChangeModelKey gives a model a service runs as an API a new key.
func (c *Client) ChangeModelKey(orgID, projectID, serviceID string) ([]ModelCaller, error) {
	resp, err := c.do("POST", "/api/v1/orgs/"+orgID+"/projects/"+projectID+"/services/"+serviceID+"/model-key", nil)
	if err != nil {
		return nil, err
	}
	out, err := decode[struct {
		Callers []ModelCaller `json:"callers"`
	}](resp)
	return out.Callers, err
}

func (c *Client) DetachModel(orgID, projectID, serviceID, modelID string) error {
	return c.doNoContent("DELETE", "/api/v1/orgs/"+orgID+"/projects/"+projectID+"/services/"+serviceID+"/models/"+modelID)
}

func tokenBase(orgID, projectID string) string {
	return "/api/v1/orgs/" + orgID + "/projects/" + projectID + "/model-tokens"
}

func (c *Client) ListModelTokens(orgID, projectID string) ([]ModelToken, error) {
	resp, err := c.do("GET", tokenBase(orgID, projectID), nil)
	if err != nil {
		return nil, err
	}
	out, err := decode[struct {
		Tokens []ModelToken `json:"tokens"`
	}](resp)
	return out.Tokens, err
}

// GetModelToken finds a saved token by its name or ID.
func (c *Client) GetModelToken(orgID, projectID, ref string) (*ModelToken, error) {
	tokens, err := c.ListModelTokens(orgID, projectID)
	if err != nil {
		return nil, err
	}
	for i := range tokens {
		if tokens[i].ID == ref || tokens[i].Name == ref {
			return &tokens[i], nil
		}
	}
	return nil, fmt.Errorf("no saved token named %q", ref)
}

func (c *Client) AddModelToken(orgID, projectID, name, token string, everyProject bool) (*ModelToken, error) {
	resp, err := c.do("POST", tokenBase(orgID, projectID), map[string]any{"name": name, "token": token, "every_project": everyProject})
	if err != nil {
		return nil, err
	}
	out, err := decode[ModelToken](resp)
	return &out, err
}

func (c *Client) ReplaceModelToken(orgID, projectID, id, token string) error {
	resp, err := c.do("PUT", tokenBase(orgID, projectID)+"/"+id, map[string]string{"token": token})
	if err != nil {
		return err
	}
	_, err = decode[ModelToken](resp)
	return err
}

func (c *Client) DeleteModelToken(orgID, projectID, id string) error {
	return c.doNoContent("DELETE", tokenBase(orgID, projectID)+"/"+id)
}
