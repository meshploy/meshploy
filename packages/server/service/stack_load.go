package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"path"
	"path/filepath"
	"strings"

	"github.com/compose-spec/compose-go/v2/dotenv"
	"github.com/compose-spec/compose-go/v2/loader"
	composetypes "github.com/compose-spec/compose-go/v2/types"
)

// loadCompose parses a compose definition without reading anything from this
// machine. Every parse of a stack's file goes through it.
//
// The compose loader is written for the machine a person runs compose on, so it
// opens the paths a file names: env_file, label_file, include, extends. Here the
// file is written by a member and the machine is the API's, whose environment
// and disk hold the install's secrets, so none of those paths may be opened.
//
// include and extends from another file are refused. A label_file is dropped, as
// labels are. The env_file entries come back from composeEnvFiles, to be read
// through the stack's own files.
func loadCompose(ctx context.Context, spec string, env map[string]string, options ...func(*loader.Options)) (*composetypes.Project, error) {
	details := composetypes.ConfigDetails{
		WorkingDir:  "/",
		ConfigFiles: []composetypes.ConfigFile{{Filename: "docker-compose.yml", Content: []byte(spec)}},
		// The loader adds names of its own to the map it is given.
		Environment: maps.Clone(env),
	}
	options = append([]func(*loader.Options){loader.WithSkipValidation}, options...)
	options = append(options, noLocalFiles)

	model, err := loader.LoadModelWithContext(ctx, details, options...)
	if err != nil {
		return nil, err
	}
	if model["include"] != nil {
		return nil, errors.New("include is not supported: put the services in this file")
	}
	if services, ok := model["services"].(map[string]any); ok {
		for _, svc := range services {
			if m, ok := svc.(map[string]any); ok {
				delete(m, "label_file")
				delete(m, "env_file")
			}
		}
	}
	return loader.ModelToProject(model, loader.ToOptions(&details, options), details)
}

// noLocalFiles takes away every way the loader has of opening a path.
func noLocalFiles(o *loader.Options) {
	o.SkipInclude = true
	o.SkipResolveEnvironment = true
	o.ResourceLoaders = []loader.ResourceLoader{refuseFiles{}}
}

// refuseFiles answers for every file an extends names, before the loader's own
// reader of local paths is asked.
type refuseFiles struct{}

func (refuseFiles) Accept(string) bool { return true }
func (refuseFiles) Dir(string) string  { return "" }
func (refuseFiles) Load(_ context.Context, p string) (string, error) {
	return "", fmt.Errorf("extends from another file (%s) is not supported: put the service in this file", p)
}

// composeEnvFiles is what each service's env_file names, with the paths as
// written.
func composeEnvFiles(ctx context.Context, spec string, env map[string]string) (map[string][]composetypes.EnvFile, error) {
	if !strings.Contains(spec, "env_file") {
		return nil, nil
	}
	details := composetypes.ConfigDetails{
		WorkingDir:  "/",
		ConfigFiles: []composetypes.ConfigFile{{Filename: "docker-compose.yml", Content: []byte(spec)}},
		Environment: maps.Clone(env),
	}
	model, err := loader.LoadModelWithContext(ctx, details, loader.WithSkipValidation, noLocalFiles,
		func(o *loader.Options) { o.ResolvePaths = false })
	if err != nil {
		return nil, err
	}
	out := map[string][]composetypes.EnvFile{}
	services, _ := model["services"].(map[string]any)
	for name, svc := range services {
		m, _ := svc.(map[string]any)
		entries, _ := m["env_file"].([]any)
		for _, e := range entries {
			f := composetypes.EnvFile{Required: true}
			switch v := e.(type) {
			case string:
				f.Path = v
			case map[string]any:
				f.Path, _ = v["path"].(string)
				f.Format, _ = v["format"].(string)
				if required, ok := v["required"].(bool); ok {
					f.Required = composetypes.OptOut(required)
				}
			}
			if f.Path != "" {
				out[name] = append(out[name], f)
			}
		}
	}
	return out, nil
}

// resolveServiceEnv gives each service the environment compose would: what its
// env_file entries hold, under what its environment: sets.
//
// The .env beside the compose file is the stack's variables. It is what compose
// fills ${NAME} from and is seldom committed, so the variables stand for it and
// win over a committed one. Any other file is read from files; one that is
// required and cannot be read stops the apply, as it stops compose, rather than
// starting a service without its settings.
func resolveServiceEnv(ctx context.Context, project *composetypes.Project, spec string, env map[string]string, files stackFileSource) ([]string, error) {
	envFiles, err := composeEnvFiles(ctx, spec, env)
	if err != nil {
		return nil, err
	}
	lookup := func(k string) (string, bool) { v, ok := env[k]; return v, ok }
	var notes []string
	for name, svc := range project.Services {
		own := svc.Environment.Resolve(lookup)
		merged := composetypes.Mapping{}
		for _, f := range envFiles[name] {
			data, readErr := []byte(nil), errors.New("this apply was sent no files")
			if files != nil {
				data, readErr = files(f.Path)
			}
			if readErr == nil {
				err := dotenv.ParseWithFormat(bytes.NewReader(data), f.Path, merged, func(k string) (string, bool) {
					if v, ok := env[k]; ok {
						return v, true
					}
					if v, ok := own[k]; ok && v != nil {
						return *v, true
					}
					return "", false
				}, f.Format)
				if err != nil {
					// The parser's message repeats the line, which holds a value.
					return nil, fmt.Errorf("%s: env_file %s could not be parsed", name, f.Path)
				}
			}
			if path.Clean(filepath.ToSlash(f.Path)) == ".env" {
				maps.Copy(merged, env)
				if readErr == nil || len(env) > 0 || !f.Required {
					continue
				}
				return nil, fmt.Errorf("%s reads its environment from .env: set the stack's variables, which stand for that file", name)
			}
			if readErr != nil {
				if f.Required {
					return nil, fmt.Errorf("%s: env_file %s could not be read: %w", name, f.Path, readErr)
				}
				notes = append(notes, fmt.Sprintf("%s: env_file %s left out: it could not be read (%v)", name, f.Path, readErr))
			}
		}
		svc.Environment = merged.ToMappingWithEquals().OverrideBy(own)
		project.Services[name] = svc
	}
	return notes, nil
}
