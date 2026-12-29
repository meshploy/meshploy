package dokploy

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// What a workload's variables are, read the way Dokploy reads them.
//
// A running application answers for itself: Docker holds the environment it
// was started with. A compose app does not. Its variables fill ${NAME} in the
// file, and no container shows which they were, so they come from the .env
// Dokploy wrote beside the compose file when it last deployed. Where there is
// none, they are worked out from Dokploy's rows as a deploy would.

// npmEnvLine is the line the dotenv package reads, which is what Dokploy parses
// its own blocks with.
var npmEnvLine = regexp.MustCompile("(?m)^\\s*(?:export\\s+)?([\\w.-]+)(?:\\s*=\\s*?|:\\s+?)(\\s*'(?:\\\\'|[^'])*'|\\s*\"(?:\\\\\"|[^\"])*\"|\\s*`(?:\\\\`|[^`])*`|[^#\\r\\n]+)?\\s*(?:#.*)?$")

// parseBlock reads an environment block as Dokploy stores it.
func parseBlock(block string) map[string]string {
	out := map[string]string{}
	block = strings.ReplaceAll(strings.ReplaceAll(block, "\r\n", "\n"), "\r", "\n")
	for _, m := range npmEnvLine.FindAllStringSubmatch(block, -1) {
		v := strings.TrimSpace(m[2])
		if n := len(v); n >= 2 && strings.ContainsRune("'\"`", rune(v[0])) && v[n-1] == v[0] {
			quote := v[0]
			v = v[1 : n-1]
			if quote == '"' {
				v = strings.ReplaceAll(strings.ReplaceAll(v, `\n`, "\n"), `\r`, "\r")
			}
		}
		out[m[1]] = v
	}
	return out
}

// dokployRef is ${{project.NAME}}, ${{environment.NAME}} or ${{NAME}}.
var dokployRef = regexp.MustCompile(`\$\{\{(.*?)\}\}`)

// resolveVariables fills Dokploy's own references in a workload's block from
// the project's, the environment's and the block itself. One that names nothing
// is an error, as it is for a deploy.
func resolveVariables(own, project, environment string) (map[string]string, error) {
	for _, block := range []string{own, project, environment} {
		if hasEncrypted(block) {
			return nil, errors.New("they are encrypted with a key this server no longer has")
		}
		// Looked for before parsing: an unquoted reference with a # in it is
		// cut there.
		if strings.Contains(block, "${{vault.") {
			return nil, errors.New("some come from a secrets vault Dokploy reads when it deploys")
		}
	}
	vars, projectVars, environmentVars := parseBlock(own), parseBlock(project), parseBlock(environment)
	out := make(map[string]string, len(vars))
	var missing error
	for name, value := range vars {
		// Shared references first and own ones after, as Dokploy does: a
		// shared value may itself name one of the workload's variables.
		for _, pass := range []func(ref string) (string, bool, bool){
			func(ref string) (string, bool, bool) {
				if n, ok := strings.CutPrefix(ref, "project."); ok {
					v, found := projectVars[n]
					return v, found, true
				}
				if n, ok := strings.CutPrefix(ref, "environment."); ok {
					v, found := environmentVars[n]
					return v, found, true
				}
				return "", false, false
			},
			func(ref string) (string, bool, bool) { v, found := vars[ref]; return v, found, true },
		} {
			value = dokployRef.ReplaceAllStringFunc(value, func(m string) string {
				ref := m[3 : len(m)-2]
				v, found, mine := pass(ref)
				if !mine {
					return m
				}
				if !found {
					if missing == nil {
						missing = fmt.Errorf("%s names %s, which is not set", name, ref)
					}
					return m
				}
				return v
			})
		}
		out[name] = value
	}
	if missing != nil {
		return nil, missing
	}
	return out, nil
}

var (
	envFileKey    = regexp.MustCompile(`^(?:export\s+)?([A-Za-z0-9_.\-\[\]]+)[ \t]*[=:]`)
	envFileEscape = regexp.MustCompile(`\\(?:[abcfnrtv$"\\]|0\d{0,3})`)
)

// parseEnvFile reads a .env file as docker compose does.
func parseEnvFile(content string) map[string]string {
	out := map[string]string{}
	expand := func(v string) string {
		// $$ is a literal $, which must not start a variable.
		const dollar = "\x00"
		return strings.ReplaceAll(interpolate(strings.ReplaceAll(v, "$$", dollar), out), dollar, "$")
	}
	rest := strings.ReplaceAll(content, "\r\n", "\n")
	for {
		rest = strings.TrimLeft(rest, " \t\n")
		if rest == "" {
			return out
		}
		m := envFileKey.FindStringSubmatchIndex(rest)
		if rest[0] == '#' || m == nil {
			_, rest, _ = strings.Cut(rest, "\n")
			continue
		}
		key := rest[m[2]:m[3]]
		rest = strings.TrimLeft(rest[m[1]:], " \t")
		if rest != "" && (rest[0] == '"' || rest[0] == '\'') {
			if value, after, ok := quotedValue(rest); ok {
				if rest[0] == '"' {
					value = expand(envFileEscape.ReplaceAllStringFunc(value, unescape))
				}
				out[key], rest = value, after
				continue
			}
		}
		var line string
		line, rest, _ = strings.Cut(rest, "\n")
		line, _, _ = strings.Cut(line, " #")
		out[key] = expand(strings.TrimRight(line, " \t"))
	}
}

// quotedValue is what a quoted value holds, with its escaped quotes undone and
// every other escape left for the caller.
func quotedValue(s string) (value, rest string, ok bool) {
	quote := s[0]
	var b strings.Builder
	for i := 1; i < len(s); i++ {
		switch c := s[i]; {
		case c == '\\' && i+1 < len(s) && s[i+1] == quote:
			b.WriteByte(quote)
			i++
		case c == '\\' && i+1 < len(s):
			b.WriteByte(c)
			b.WriteByte(s[i+1])
			i++
		case c == quote:
			return b.String(), s[i+1:], true
		default:
			b.WriteByte(c)
		}
	}
	return "", "", false
}

func unescape(m string) string {
	if m == `\$` {
		return "$$"
	}
	if strings.HasPrefix(m, `\0`) {
		m = `\` + m[2:]
	}
	v, _, _, err := strconv.UnquoteChar(m, '"')
	if err != nil {
		return m
	}
	return string(v)
}

// dokployAdds are the variables Dokploy puts in a compose app's .env itself.
var dokployAdds = []string{"APP_NAME", "COMPOSE_PROJECT_NAME", "COMPOSE_PREFIX", "DOCKER_CONFIG"}

// composeVariables are the variables a compose app runs with, or why they
// cannot be known.
func composeVariables(src Source, r Row) (map[string]string, error) {
	app := r.Str("appName")
	stack := r.Str("composeType") == "stack"
	if file, ok := src.ComposeEnv[app]; ok && !stack {
		vars := parseEnvFile(file)
		if vars["APP_NAME"] == app {
			return withoutDokployAdds(src, r, vars), nil
		}
		if createsNoEnvFile(r) {
			return vars, nil // the repository's own, which is what compose reads
		}
	}
	if !stack && createsNoEnvFile(r) {
		return nil, nil
	}
	project, environment := sharedBlocks(src.Rows, r)
	return resolveVariables(r.Str("env"), project, environment)
}

// createsNoEnvFile is an app told not to write a .env, whose stored variables
// then reach nothing. An older Dokploy has no such setting and always writes.
func createsNoEnvFile(r Row) bool {
	v, ok := r["createEnvFile"].(bool)
	return ok && !v
}

func withoutDokployAdds(src Source, r Row, vars map[string]string) map[string]string {
	own := parseBlock(r.Str("env"))
	file := composeContent(src, r)
	for _, name := range dokployAdds {
		if _, set := own[name]; !set && !strings.Contains(file, name) {
			delete(vars, name)
		}
	}
	return vars
}

// composeContent is a compose app's file: pasted into Dokploy, or as its
// checkout has it.
func composeContent(src Source, r Row) string {
	if r.Str("sourceType") == "raw" {
		return r.Str("composeFile")
	}
	return src.ComposeFiles[r.Str("appName")]
}

// sharedBlocks are the variables of the project and the environment a workload
// is in.
func sharedBlocks(rows map[string][]Row, r Row) (project, environment string) {
	projectID := r.Str("projectId")
	for _, e := range rows["environment"] {
		if e.Str("environmentId") == r.Str("environmentId") && e.Str("environmentId") != "" {
			environment, projectID = e.Str("env"), e.Str("projectId")
		}
	}
	for _, p := range rows["project"] {
		if p.Str("projectId") == projectID && projectID != "" {
			project = p.Str("env")
		}
	}
	return project, environment
}

// envBlock writes variables as a KEY=value block, in a stable order. A block
// has one line per variable, so one whose value has several is left out rather
// than cut at its first; severalLines names those.
func envBlock(vars map[string]string) string {
	lines := make([]string, 0, len(vars))
	for _, k := range slices.Sorted(maps.Keys(vars)) {
		if !strings.Contains(vars[k], "\n") {
			lines = append(lines, k+"="+vars[k])
		}
	}
	return strings.Join(lines, "\n")
}

// severalLines are the variables a block cannot hold.
func severalLines(vars map[string]string) []string {
	var out []string
	for _, k := range slices.Sorted(maps.Keys(vars)) {
		if strings.Contains(vars[k], "\n") {
			out = append(out, k)
		}
	}
	return out
}

// severalLinesReason says what happens to them.
func severalLinesReason(names []string) string {
	return strings.Join(names, ", ") + plural(len(names), " holds", " hold") +
		" several lines, which a service's variables cannot: set " + plural(len(names), "it", "them") + " in a variable group after the move"
}

// dockerEnv is the environment Docker holds for a workload, as variables.
func dockerEnv(env []string) map[string]string {
	out := make(map[string]string, len(env))
	for _, line := range env {
		if k, v, ok := strings.Cut(line, "="); ok && k != "" {
			out[k] = v
		}
	}
	return out
}

// workloadVariables are what an application or database runs with: Docker's
// answer, or for one Docker has never run, what Dokploy would start it with.
func workloadVariables(src Source, r Row) (map[string]string, error) {
	name := r.Str("appName")
	if name != "" {
		if svc, ok := src.Docker.Service(name); ok && len(svc.Env) > 0 {
			return dockerEnv(svc.Env), nil
		}
		for _, c := range src.Docker.Containers {
			if c.Name == name && len(c.Env) > 0 {
				return dockerEnv(c.Env), nil
			}
		}
	}
	project, environment := sharedBlocks(src.Rows, r)
	return resolveVariables(r.Str("env"), project, environment)
}
