package mcpserver

import (
	"context"
	"fmt"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	mcpsdk "github.com/mark3labs/mcp-go/server"
	"github.com/meshploy/packages/client"
)

func (s *srv) registerModelTools(ms *mcpsdk.MCPServer) {
	project := mcp.WithString("project_id", mcp.Required(), mcp.Description("Project ID"))
	model := mcp.WithString("model_id", mcp.Required(), mcp.Description("Model ID or name"))
	savedToken := mcp.WithString("token_name", mcp.Description("Name of a Hugging Face token saved on the Models page, for a gated or private repository. Never ask the user for the token itself"))
	service := mcp.WithString("service_id", mcp.Required(), mcp.Description("Service ID or name"))

	ms.AddTool(mcp.NewTool("list_models",
		mcp.WithDescription("List a project's models: their source, files with checksums, the services using them, and which machines have them (downloading, ready or failed, with the reason). A level also lists what it may use from the levels above."),
		project,
	), s.handleListModels)

	ms.AddTool(mcp.NewTool("lookup_model",
		mcp.WithDescription("List the files of a Hugging Face repository with their sizes, its commit and its license. Use it to choose files for create_model. Meshploy does not review licenses: tell the user what it says. A file with runs_code can run code put in it when it is loaded: prefer safetensors, ONNX or GGUF, and tell the user when only such a file will do."),
		project,
		mcp.WithString("repo", mcp.Required(), mcp.Description("Repository, e.g. fal/AuraFace-v1")),
		mcp.WithString("revision", mcp.Description("Branch, tag or commit (default main)")),
		savedToken,
	), s.handleLookupModel)

	ms.AddTool(mcp.NewTool("create_model",
		mcp.WithDescription("Add a model to a project: files of a Hugging Face repository (kept at the commit it is at now), or files at https addresses. Nothing is downloaded until a service that uses it is deployed, or download_model is called. Then use attach_model."),
		project,
		mcp.WithString("name", mcp.Required(), mcp.Description("Small letters, digits and dashes, e.g. auraface")),
		mcp.WithString("repo", mcp.Description("Hugging Face repository; leave out for files at addresses")),
		mcp.WithString("revision", mcp.Description("Branch, tag or commit (default main)")),
		mcp.WithString("files", mcp.Required(), mcp.Description("One file a line. For a repository: the file's path in it. For addresses: \"path https://address [sha256]\"")),
		savedToken,
		mcp.WithNumber("storage_gb", mcp.Description("The most the files may take, in GB. Needed for files at addresses larger than 1 GB")),
	), s.handleCreateModel)

	ms.AddTool(mcp.NewTool("attach_model",
		mcp.WithDescription("Mount a model in an app, read-only. The app has it from its next deploy, which waits for the download and leaves what runs alone until it is done. Attaching again moves it to another path."),
		project, service, model,
		mcp.WithString("mount_path", mcp.Description("Folder in the container (default /models/<name>)")),
	), s.handleAttachModel)

	ms.AddTool(mcp.NewTool("detach_model",
		mcp.WithDescription("Take a model out of an app, from its next deploy."),
		project, service, model,
	), s.handleDetachModel)

	ms.AddTool(mcp.NewTool("run_model",
		mcp.WithDescription("Run a chat model (GGUF files) as an API: makes an app of llama.cpp's server with the model attached and deploys it. It answers as OpenAI's API does, inside the cluster only, with a key. Attach the variable group it returns to the apps that call it: OPENAI_BASE_URL, OPENAI_API_KEY and OPENAI_MODEL. Follow it with list_deployments."),
		project, model,
		mcp.WithString("name", mcp.Description("The app's name (default <model>-api)")),
		mcp.WithString("file", mcp.Description("Which of the model's GGUF files to run; needed when it has several")),
	), s.handleRunModel)

	ms.AddTool(mcp.NewTool("ask_model",
		mcp.WithDescription("Send one message to a model that runs as an API, to check that it works. It answers in at most 300 tokens and remembers nothing. Name the app run_model made, once its deployment has succeeded."),
		project, service,
		mcp.WithString("message", mcp.Required(), mcp.Description("What to say to it")),
	), s.handleAskModel)

	ms.AddTool(mcp.NewTool("change_model_key",
		mcp.WithDescription("Give a model that runs as an API a new key. The app starts again, the old key stops working, and the apps of the same level that call it are started again with the new one. Returns who has the key; one with restarted false has to be deployed again, or is a job that takes it at its next run. Confirm with the user before calling."),
		project, service,
	), s.handleChangeModelKey)

	ms.AddTool(mcp.NewTool("download_model",
		mcp.WithDescription("Download a model to a machine now, ahead of a deploy. Follow it with list_models."),
		project, model,
		mcp.WithString("node_id", mcp.Description("Node ID (default the machine with the most memory free)")),
	), s.handleDownloadModel)

	ms.AddTool(mcp.NewTool("delete_model",
		mcp.WithDescription("DESTRUCTIVE - delete a model and its files on every machine. Refused while a service uses it. Confirm with the user before calling."),
		project, model,
	), s.handleDeleteModel)
}

func (s *srv) handleListModels(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	models, err := s.c.ListModels(s.orgID, mcp.ParseString(req, "project_id", ""))
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	if models == nil {
		models = []client.Model{}
	}
	for _, m := range models {
		for i, f := range m.Files {
			// What follows an address's ? can be the right to read it.
			m.Files[i].URL, _, _ = strings.Cut(f.URL, "?")
		}
	}
	return jsonResult(models)
}

func (s *srv) handleLookupModel(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	credential, err := s.savedToken(req)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	rev, err := s.c.LookupModel(s.orgID, mcp.ParseString(req, "project_id", ""), mcp.ParseString(req, "repo", ""), mcp.ParseString(req, "revision", ""), credential)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return jsonResult(rev)
}

func (s *srv) handleCreateModel(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	body := client.CreateModelBody{
		Name: mcp.ParseString(req, "name", ""), Source: "huggingface",
		Repo: mcp.ParseString(req, "repo", ""), Revision: mcp.ParseString(req, "revision", ""),
		StorageGB: mcp.ParseInt(req, "storage_gb", 0),
	}
	if body.Repo == "" {
		body.Source = "url"
	}
	var err error
	if body.CredentialID, err = s.savedToken(req); err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	for _, line := range strings.Split(mcp.ParseString(req, "files", ""), "\n") {
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		if body.Source == "huggingface" {
			body.Files = append(body.Files, client.ModelFileBody{Path: line})
			continue
		}
		parts := strings.Fields(line)
		if len(parts) < 2 || len(parts) > 3 {
			return mcp.NewToolResultError(fmt.Sprintf("%q: write each file as its path, its address and, if known, its SHA-256", line)), nil
		}
		f := client.ModelFileBody{Path: parts[0], URL: parts[1]}
		if len(parts) == 3 {
			f.SHA256 = parts[2]
		}
		body.Files = append(body.Files, f)
	}
	m, err := s.c.CreateModel(s.orgID, mcp.ParseString(req, "project_id", ""), body)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return jsonResult(m)
}

// savedToken is the id of the saved token a call names, "" for none.
func (s *srv) savedToken(req mcp.CallToolRequest) (string, error) {
	name := mcp.ParseString(req, "token_name", "")
	if name == "" {
		return "", nil
	}
	t, err := s.c.GetModelToken(s.orgID, mcp.ParseString(req, "project_id", ""), name)
	if err != nil {
		return "", err
	}
	return t.ID, nil
}

// serviceAndModel finds what an attach or a detach names.
func (s *srv) serviceAndModel(req mcp.CallToolRequest) (projectID, serviceID string, m *client.Model, err error) {
	projectID = mcp.ParseString(req, "project_id", "")
	svc, err := s.c.GetServiceByName(s.orgID, projectID, mcp.ParseString(req, "service_id", ""))
	if err != nil {
		return "", "", nil, err
	}
	m, err = s.c.GetModelByName(s.orgID, projectID, mcp.ParseString(req, "model_id", ""))
	return projectID, svc.ID, m, err
}

func (s *srv) handleAttachModel(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	projectID, serviceID, m, err := s.serviceAndModel(req)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	at, err := s.c.AttachModel(s.orgID, projectID, serviceID, m.ID, mcp.ParseString(req, "mount_path", ""))
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return mcp.NewToolResultText(fmt.Sprintf("model %q attached at %s. Deploy the service to have it there.", m.Name, at)), nil
}

func (s *srv) handleDetachModel(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	projectID, serviceID, m, err := s.serviceAndModel(req)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	if err := s.c.DetachModel(s.orgID, projectID, serviceID, m.ID); err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return mcp.NewToolResultText(fmt.Sprintf("model %q detached. The service keeps it until its next deploy.", m.Name)), nil
}

func (s *srv) handleDownloadModel(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	projectID := mcp.ParseString(req, "project_id", "")
	m, err := s.c.GetModelByName(s.orgID, projectID, mcp.ParseString(req, "model_id", ""))
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	c, err := s.c.DownloadModel(s.orgID, projectID, m.ID, mcp.ParseString(req, "node_id", ""))
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return jsonResult(c)
}

func (s *srv) handleRunModel(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	projectID := mcp.ParseString(req, "project_id", "")
	m, err := s.c.GetModelByName(s.orgID, projectID, mcp.ParseString(req, "model_id", ""))
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	file := mcp.ParseString(req, "file", "")
	check, err := s.c.CheckRunModel(s.orgID, projectID, m.ID, file)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	r, err := s.c.RunModel(s.orgID, projectID, m.ID, mcp.ParseString(req, "name", ""), file)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return jsonResult(struct {
		*client.RunningModel
		Memory *client.ModelRunCheck `json:"memory"`
	}{r, check})
}

// projectAndService finds the service a call names.
func (s *srv) projectAndService(req mcp.CallToolRequest) (projectID, serviceID string, err error) {
	projectID = mcp.ParseString(req, "project_id", "")
	svc, err := s.c.GetServiceByName(s.orgID, projectID, mcp.ParseString(req, "service_id", ""))
	if err != nil {
		return "", "", err
	}
	return projectID, svc.ID, nil
}

func (s *srv) handleAskModel(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	projectID, serviceID, err := s.projectAndService(req)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	answer, err := s.c.AskModel(s.orgID, projectID, serviceID, mcp.ParseString(req, "message", ""))
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return jsonResult(answer)
}

func (s *srv) handleChangeModelKey(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	projectID, serviceID, err := s.projectAndService(req)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	callers, err := s.c.ChangeModelKey(s.orgID, projectID, serviceID)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return jsonResult(map[string]any{"callers": callers})
}

func (s *srv) handleDeleteModel(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	projectID := mcp.ParseString(req, "project_id", "")
	m, err := s.c.GetModelByName(s.orgID, projectID, mcp.ParseString(req, "model_id", ""))
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	if err := s.c.DeleteModel(s.orgID, projectID, m.ID); err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return mcp.NewToolResultText(fmt.Sprintf("model %q deleted", m.Name)), nil
}
