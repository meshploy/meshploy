package dokploy

import (
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/meshploy/apps/cli/internal/migrate"
)

// traefikDir is where Dokploy keeps Traefik's configuration. A var for tests.
var traefikDir = "/etc/dokploy/traefik/dynamic"

// CollectDetect reads what detection shows: Dokploy's version and schema, the
// edge and the resources, without reading Dokploy's rows.
func CollectDetect(r migrate.Runner) (Source, error) {
	return collect(r, false)
}

// Collect reads everything the plan needs from this host. Detection is filled
// even when the rest cannot be read, so the reason can be shown.
func Collect(r migrate.Runner) (Source, error) {
	return collect(r, true)
}

// Machine is the reading without Dokploy's own records: what detect reports,
// the machine and its edge. A copy that lists fields instead once left out the
// edge's holder, and called Dokploy's Traefik a custom edge.
func (s Source) Machine() Source {
	s.Rows, s.PathMB, s.ComposeFiles, s.ComposeEnv = nil, nil, nil, nil
	return s
}

func collect(r migrate.Runner, withRows bool) (Source, error) {
	var src Source
	docker, err := migrate.ReadDocker(r)
	if err != nil {
		return src, err
	}
	src.Docker = docker
	src.Detection = Detect(r, docker)
	if !src.Detection.Dokploy {
		return src, nil
	}
	src.Resources = migrate.ReadResources(docker)
	if listeners, err := migrate.ReadListeners(r); err == nil {
		src.Listeners = listeners
		src.EdgeHolder = migrate.FindPortHolder(r, docker, listeners, 443, 80)
	}
	if entries, err := os.ReadDir(traefikDir); err == nil {
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".yml") && e.Name() != "dokploy.yml" && e.Name() != "middlewares.yml" {
				src.DynamicFiles++
			}
		}
	}
	if info, err := os.Stat(filepath.Join(traefikDir, "acme.json")); err == nil {
		src.AcmeBytes = info.Size()
	}
	if !src.Detection.Supported || !withRows {
		return src, nil
	}
	rows, err := Read(r, src.Detection)
	if err != nil {
		return src, err
	}
	decryptRows(rows, func() [][]byte { return encryptionKeys(r, docker, src.Detection.server) })
	src.Rows = rows

	// The size of each host path an app bind-mounts outside Dokploy's folders,
	// which a copy into a Meshploy volume has to move.
	src.PathMB = map[string]int{}
	for _, m := range rows["mount"] {
		path := m.Str("hostPath")
		if m.Str("type") != "bind" || path == "" || strings.HasPrefix(path, "/etc/dokploy/") {
			continue
		}
		if _, done := src.PathMB[path]; done {
			continue
		}
		if out, err := r.Output("du", "-sm", path); err == nil {
			if f := strings.Fields(out); len(f) > 0 {
				mb, _ := strconv.Atoi(f[0])
				src.PathMB[path] = mb
			}
		}
	}
	// A git-sourced compose app's file is in its checkout, not the database.
	src.ComposeFiles, src.ComposeEnv = map[string]string{}, map[string]string{}
	for _, c := range rows["compose"] {
		app := c.Str("appName")
		if app == "" || c.Str("serverId") != "" {
			continue
		}
		file := composeFilePath(c)
		if out, err := r.Output("cat", path.Join(path.Dir(file), ".env")); err == nil {
			src.ComposeEnv[app] = out
		}
		if c.Str("sourceType") == "raw" {
			continue
		}
		if out, err := r.Output("cat", file); err == nil {
			src.ComposeFiles[app] = out
		}
	}
	return src, nil
}

// composeFilePath is where Dokploy keeps a compose app's file on this host. A
// pasted one is always docker-compose.yml.
func composeFilePath(c Row) string {
	name := c.Str("composePath")
	if c.Str("sourceType") == "raw" || name == "" {
		name = "docker-compose.yml"
	}
	return path.Join("/etc/dokploy/compose", c.Str("appName"), "code", path.Clean("/"+name))
}
