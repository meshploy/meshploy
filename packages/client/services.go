package client

import (
	"bufio"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

type Service struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Slug is the name this service answers to inside the cluster.
	Slug      string `json:"slug,omitempty"`
	Type      string `json:"type"`
	Status    string `json:"status"`
	Image     string `json:"image"`
	CreatedAt string `json:"created_at"`
}

type Deployment struct {
	ID         string  `json:"id"`
	Status     string  `json:"status"`
	Image      string  `json:"image"`
	DeployedAt *string `json:"deployed_at"`
	CreatedAt  string  `json:"created_at"`
	// Log is the build and rollout log, as far as it has got.
	Log string `json:"log,omitempty"`
}

func (c *Client) ListServices(orgID, projectID string) ([]Service, error) {
	resp, err := c.do("GET", "/api/v1/orgs/"+orgID+"/projects/"+projectID+"/services", nil)
	if err != nil {
		return nil, err
	}
	return decode[[]Service](resp)
}

// GetService reads one service by id.
func (c *Client) GetService(orgID, projectID, serviceID string) (*Service, error) {
	resp, err := c.do("GET", "/api/v1/orgs/"+orgID+"/projects/"+projectID+"/services/"+serviceID, nil)
	if err != nil {
		return nil, err
	}
	return decodePtr[Service](resp)
}

func (c *Client) Deploy(orgID, projectID, serviceID string) (*Deployment, error) {
	resp, err := c.do("POST", "/api/v1/orgs/"+orgID+"/projects/"+projectID+"/services/"+serviceID+"/deployments", nil)
	if err != nil {
		return nil, err
	}
	return decodePtr[Deployment](resp)
}

func (c *Client) StartService(orgID, projectID, serviceID string) error {
	return c.doNoContent("POST", "/api/v1/orgs/"+orgID+"/projects/"+projectID+"/services/"+serviceID+"/start")
}

func (c *Client) StopService(orgID, projectID, serviceID string) error {
	return c.doNoContent("POST", "/api/v1/orgs/"+orgID+"/projects/"+projectID+"/services/"+serviceID+"/stop")
}

func (c *Client) DeleteService(orgID, projectID, serviceID string) error {
	return c.doNoContent("DELETE", "/api/v1/orgs/"+orgID+"/projects/"+projectID+"/services/"+serviceID)
}

// StreamLogs streams live container logs via SSE, writing each line to w.
// tail=0 uses the server default (200). since="" means no time filter.
// follow=false fetches a snapshot then exits.
func (c *Client) StreamLogs(orgID, projectID, serviceID string, tail int, since string, follow bool, w io.Writer) error {
	params := url.Values{}
	if tail > 0 {
		params.Set("tail", strconv.Itoa(tail))
	}
	if since != "" {
		params.Set("since", since)
	}
	if !follow {
		params.Set("follow", "false")
	}
	endpoint := c.baseURL + "/api/v1/orgs/" + orgID + "/projects/" + projectID + "/services/" + serviceID + "/logs/stream"
	if len(params) > 0 {
		endpoint += "?" + params.Encode()
	}
	req, err := http.NewRequest("GET", endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "text/event-stream")
	c.authorize(req)
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		b, _ := io.ReadAll(resp.Body)
		return httpError(resp.StatusCode, b)
	}
	scanner := bufio.NewScanner(resp.Body)
	for scanner.Scan() {
		line := scanner.Text()
		if data, ok := strings.CutPrefix(line, "data: "); ok {
			fmt.Fprintln(w, data)
		}
	}
	return scanner.Err()
}

func (c *Client) ListDeployments(orgID, projectID, serviceID string) ([]Deployment, error) {
	resp, err := c.do("GET", "/api/v1/orgs/"+orgID+"/projects/"+projectID+"/services/"+serviceID+"/deployments", nil)
	if err != nil {
		return nil, err
	}
	return decode[[]Deployment](resp)
}

func (c *Client) CancelDeployment(orgID, projectID, serviceID, deploymentID string) error {
	return c.doNoContent("DELETE", "/api/v1/orgs/"+orgID+"/projects/"+projectID+"/services/"+serviceID+"/deployments/"+deploymentID)
}

func (c *Client) RollbackDeployment(orgID, projectID, serviceID, deploymentID string) (*Deployment, error) {
	resp, err := c.do("POST", "/api/v1/orgs/"+orgID+"/projects/"+projectID+"/services/"+serviceID+"/deployments/"+deploymentID+"/rollback", nil)
	if err != nil {
		return nil, err
	}
	return decodePtr[Deployment](resp)
}

func (c *Client) RetryDeployment(orgID, projectID, serviceID, deploymentID string) (*Deployment, error) {
	resp, err := c.do("POST", "/api/v1/orgs/"+orgID+"/projects/"+projectID+"/services/"+serviceID+"/deployments/"+deploymentID+"/retry", nil)
	if err != nil {
		return nil, err
	}
	return decodePtr[Deployment](resp)
}

type BuildConfig struct {
	ID                    string  `json:"id"`
	ServiceID             string  `json:"service_id"`
	Builder               string  `json:"builder"`
	GitRepo               string  `json:"git_repo"`
	Branch                string  `json:"branch"`
	DockerfilePath        string  `json:"dockerfile_path"`
	RootDir               string  `json:"root_dir"`
	WorkspaceBuild        bool    `json:"workspace_build"`
	AutoDeploy            bool    `json:"auto_deploy"`
	GitIntegrationID      *string `json:"git_integration_id"`
	RegistryIntegrationID *string `json:"registry_integration_id"`
	LastBuiltImage        string  `json:"last_built_image"`
	LastBuiltAt           *string `json:"last_built_at"`
}

type UpdateBuildConfigBody struct {
	GitRepo               *string `json:"git_repo,omitempty"`
	Branch                *string `json:"branch,omitempty"`
	Builder               *string `json:"builder,omitempty"`
	DockerfilePath        *string `json:"dockerfile_path,omitempty"`
	RootDir               *string `json:"root_dir,omitempty"`
	WorkspaceBuild        *bool   `json:"workspace_build,omitempty"`
	AutoDeploy            *bool   `json:"auto_deploy,omitempty"`
	GitIntegrationID      *string `json:"git_integration_id,omitempty"`
	RegistryIntegrationID *string `json:"registry_integration_id,omitempty"`
}

func (c *Client) GetEnvVars(orgID, projectID, serviceID string) (string, error) {
	resp, err := c.do("GET", "/api/v1/orgs/"+orgID+"/projects/"+projectID+"/services/"+serviceID+"/env-vars", nil)
	if err != nil {
		return "", err
	}
	type body struct {
		EnvVars string `json:"env_vars"`
	}
	b, err := decode[body](resp)
	return b.EnvVars, err
}

func (c *Client) SetEnvVars(orgID, projectID, serviceID, envVars string) error {
	type body struct {
		EnvVars *string `json:"env_vars,omitempty"`
	}
	return noContent(c.do("PATCH", "/api/v1/orgs/"+orgID+"/projects/"+projectID+"/services/"+serviceID, body{EnvVars: &envVars}))
}

func (c *Client) GetBuildConfig(orgID, projectID, serviceID string) (*BuildConfig, error) {
	resp, err := c.do("GET", "/api/v1/orgs/"+orgID+"/projects/"+projectID+"/services/"+serviceID+"/build-config", nil)
	if err != nil {
		return nil, err
	}
	return decodePtr[BuildConfig](resp)
}

func (c *Client) UpdateBuildConfig(orgID, projectID, serviceID string, body UpdateBuildConfigBody) (*BuildConfig, error) {
	resp, err := c.do("PATCH", "/api/v1/orgs/"+orgID+"/projects/"+projectID+"/services/"+serviceID+"/build-config", body)
	if err != nil {
		return nil, err
	}
	return decodePtr[BuildConfig](resp)
}

func (c *Client) GetBuildEnvVars(orgID, projectID, serviceID string) (string, error) {
	resp, err := c.do("GET", "/api/v1/orgs/"+orgID+"/projects/"+projectID+"/services/"+serviceID+"/build-config/env-vars", nil)
	if err != nil {
		return "", err
	}
	type body struct {
		BuildEnvVars string `json:"build_env_vars"`
	}
	b, err := decode[body](resp)
	return b.BuildEnvVars, err
}

func (c *Client) SetBuildEnvVars(orgID, projectID, serviceID, envVars string) error {
	type body struct {
		BuildEnvVars string `json:"build_env_vars"`
	}
	return noContent(c.do("PUT", "/api/v1/orgs/"+orgID+"/projects/"+projectID+"/services/"+serviceID+"/build-config/env-vars", body{BuildEnvVars: envVars}))
}

// ServicePortBody is one container port. Left empty on create, the API gives
// the service a single HTTP port 3000, which is only right for a service that
// happens to listen there: anything else - a migrated workload, an image that
// listens on 80 - has to say so, or its route is published to a port nothing
// answers on.
type ServicePortBody struct {
	Name      string `json:"name"`
	Port      int    `json:"port"`
	IsHTTP    bool   `json:"is_http"`
	IsPrimary bool   `json:"is_primary"`
	// IsPublic gets the port a NodePort, which is what a route target dials.
	IsPublic bool `json:"is_public"`
}

type CreateServiceBody struct {
	Name          string            `json:"name"`
	Image         string            `json:"image,omitempty"`
	NodeID        *string           `json:"node_id,omitempty"`
	EnvVars       string            `json:"env_vars,omitempty"`
	Ports         []ServicePortBody `json:"ports,omitempty"`
	Replicas      int               `json:"replicas,omitempty"`
	CPURequest    string            `json:"cpu_request,omitempty"`
	CPULimit      string            `json:"cpu_limit,omitempty"`
	MemoryRequest string            `json:"memory_request,omitempty"`
	MemoryLimit   string            `json:"memory_limit,omitempty"`
	GitRepo       string            `json:"git_repo,omitempty"`
	// FromUpload builds the service from a folder sent with UploadSource.
	FromUpload bool   `json:"from_upload,omitempty"`
	Branch     string `json:"branch,omitempty"`
	RootDir    string `json:"root_dir,omitempty"`
	// WorkspaceBuild builds RootDir's app from the repository's root, for an
	// app using its JavaScript workspace's packages.
	WorkspaceBuild bool   `json:"workspace_build,omitempty"`
	BuildCommand   string `json:"build_command,omitempty"`
	BuildEnvVars   string `json:"build_env_vars,omitempty"`
	Builder        string `json:"builder,omitempty"`
	Type           string `json:"type,omitempty"`
	Engine         string `json:"engine,omitempty"`
	Version        string `json:"version,omitempty"`
	StorageGB      int    `json:"storage_gb,omitempty"`
	// Database credentials. Left empty the API names them after the service
	// and generates a password; a migration sends the ones the data already
	// uses, because the dump it will restore expects them.
	DBName     string `json:"db_name,omitempty"`
	DBUser     string `json:"db_user,omitempty"`
	DBPassword string `json:"db_password,omitempty"`
}

type UpdateServiceBody struct {
	Name          *string `json:"name,omitempty"`
	Image         *string `json:"image,omitempty"`
	NodeID        *string `json:"node_id,omitempty"`
	Replicas      *int    `json:"replicas,omitempty"`
	CPURequest    *string `json:"cpu_request,omitempty"`
	CPULimit      *string `json:"cpu_limit,omitempty"`
	MemoryRequest *string `json:"memory_request,omitempty"`
	MemoryLimit   *string `json:"memory_limit,omitempty"`
	EnvVars       *string `json:"env_vars,omitempty"`

	// The ready check over HTTP. An empty ReadyPath turns it off.
	ReadyPath      *string `json:"ready_path,omitempty"`
	ReadyPort      *int    `json:"ready_port,omitempty"`
	ReadyStartSecs *int    `json:"ready_start_secs,omitempty"`
	LivePath       *string `json:"live_path,omitempty"`

	// The request limit. A MaxConcurrent of 0 turns it off.
	MaxConcurrent *int `json:"max_concurrent,omitempty"`
	MaxWaiting    *int `json:"max_waiting,omitempty"`
	MaxWaitSecs   *int `json:"max_wait_secs,omitempty"`
}

func (c *Client) CreateService(orgID, projectID string, body CreateServiceBody) (*Service, error) {
	resp, err := c.do("POST", "/api/v1/orgs/"+orgID+"/projects/"+projectID+"/services", body)
	if err != nil {
		return nil, err
	}
	return decodePtr[Service](resp)
}

func (c *Client) UpdateService(orgID, projectID, serviceID string, body UpdateServiceBody) (*Service, error) {
	resp, err := c.do("PATCH", "/api/v1/orgs/"+orgID+"/projects/"+projectID+"/services/"+serviceID, body)
	if err != nil {
		return nil, err
	}
	return decodePtr[Service](resp)
}

type DatabaseConfig struct {
	ServiceID string `json:"service_id"`
	// Slug is what the database's Kubernetes objects are named from - its
	// Deployment, its Service and its claim - which is not the service's own
	// slug.
	Slug      string `json:"slug"`
	Engine    string `json:"engine"`
	Version   string `json:"version"`
	StorageGB int    `json:"storage_gb"`
	DBName    string `json:"db_name"`
	DBUser    string `json:"db_user"`
	NodePort  int    `json:"node_port,omitempty"`
}

type Pod struct {
	Name      string `json:"name"`
	Phase     string `json:"phase"`
	Ready     bool   `json:"ready"`
	Restarts  int32  `json:"restarts"`
	NodeName  string `json:"node_name"`
	StartedAt string `json:"started_at,omitempty"`
}

func (c *Client) GetDeployment(orgID, projectID, serviceID, deploymentID string) (*Deployment, error) {
	resp, err := c.do("GET", "/api/v1/orgs/"+orgID+"/projects/"+projectID+"/services/"+serviceID+"/deployments/"+deploymentID, nil)
	if err != nil {
		return nil, err
	}
	return decodePtr[Deployment](resp)
}

func (c *Client) GetDatabaseConfig(orgID, projectID, serviceID string) (*DatabaseConfig, error) {
	resp, err := c.do("GET", "/api/v1/orgs/"+orgID+"/projects/"+projectID+"/services/"+serviceID+"/database-config", nil)
	if err != nil {
		return nil, err
	}
	return decodePtr[DatabaseConfig](resp)
}

type QueryResult struct {
	Columns []string        `json:"columns"`
	Rows    [][]interface{} `json:"rows"`
	Count   int             `json:"count"`
}

// UpdateDatabaseConfigBody changes a database's network access. A nil field
// keeps what it has.
type UpdateDatabaseConfigBody struct {
	// MeshExposed publishes the database's port on every node, which is what a
	// TCP route to it needs.
	MeshExposed *bool `json:"mesh_exposed,omitempty"`
	// NodePort is the port to answer on; 0 asks the cluster to choose.
	NodePort *int `json:"node_port,omitempty"`
}

func (c *Client) UpdateDatabaseConfig(orgID, projectID, serviceID string, body UpdateDatabaseConfigBody) (*DatabaseConfig, error) {
	resp, err := c.do("PATCH", "/api/v1/orgs/"+orgID+"/projects/"+projectID+"/services/"+serviceID+"/database-config", body)
	if err != nil {
		return nil, err
	}
	return decodePtr[DatabaseConfig](resp)
}

// PasswordHolder is something that connects with a database's password, or a
// place it is written.
type PasswordHolder struct {
	Kind  string `json:"kind"`
	Name  string `json:"name"`
	Level string `json:"level"`
	Note  string `json:"note,omitempty"`
}

// PasswordUses is who a database's new password reaches, and what is left to
// change by hand.
type PasswordUses struct {
	Updated []PasswordHolder `json:"updated"`
	ByHand  []PasswordHolder `json:"by_hand"`
}

// DatabasePasswordChange is a password change under way. Deployment is nil
// when the database is stopped.
type DatabasePasswordChange struct {
	Deployment *Deployment  `json:"deployment,omitempty"`
	Uses       PasswordUses `json:"uses"`
}

func (c *Client) GetDatabasePasswordUses(orgID, projectID, serviceID string) (*PasswordUses, error) {
	resp, err := c.do("GET", "/api/v1/orgs/"+orgID+"/projects/"+projectID+"/services/"+serviceID+"/database-password/uses", nil)
	if err != nil {
		return nil, err
	}
	return decodePtr[PasswordUses](resp)
}

// ChangeDatabasePassword gives a database a new password; an empty one is
// generated by the API.
func (c *Client) ChangeDatabasePassword(orgID, projectID, serviceID, password string) (*DatabasePasswordChange, error) {
	body := map[string]string{}
	if password != "" {
		body["password"] = password
	}
	resp, err := c.do("POST", "/api/v1/orgs/"+orgID+"/projects/"+projectID+"/services/"+serviceID+"/database-password", body)
	if err != nil {
		return nil, err
	}
	return decodePtr[DatabasePasswordChange](resp)
}

func (c *Client) DBQuery(orgID, projectID, serviceID, query string, readOnly bool) (*QueryResult, error) {
	resp, err := c.do("POST", "/api/v1/orgs/"+orgID+"/projects/"+projectID+"/services/"+serviceID+"/db/query",
		map[string]any{"query": query, "read_only": readOnly})
	if err != nil {
		return nil, err
	}
	return decodePtr[QueryResult](resp)
}

type SchemaTable struct {
	Name    string `json:"name"`
	Columns []struct {
		Name     string `json:"name"`
		DataType string `json:"data_type"`
		Nullable bool   `json:"nullable"`
	} `json:"columns"`
}

func (c *Client) DBSchema(orgID, projectID, serviceID string) ([]SchemaTable, error) {
	resp, err := c.do("GET", "/api/v1/orgs/"+orgID+"/projects/"+projectID+"/services/"+serviceID+"/db/schema", nil)
	if err != nil {
		return nil, err
	}
	return decode[[]SchemaTable](resp)
}

func (c *Client) ListPods(orgID, projectID, serviceID string) ([]Pod, error) {
	resp, err := c.do("GET", "/api/v1/orgs/"+orgID+"/projects/"+projectID+"/services/"+serviceID+"/pods", nil)
	if err != nil {
		return nil, err
	}
	return decode[[]Pod](resp)
}

// GetServiceByName resolves a service by ID or name within a project.
func (c *Client) GetServiceByName(orgID, projectID, ref string) (*Service, error) {
	services, err := c.ListServices(orgID, projectID)
	if err != nil {
		return nil, err
	}
	for i, s := range services {
		if s.ID == ref || s.Name == ref {
			return &services[i], nil
		}
	}
	return nil, ErrNotFound("service", ref)
}
