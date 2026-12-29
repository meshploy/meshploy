package service

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	composetypes "github.com/compose-spec/compose-go/v2/types"
)

func value(t *testing.T, p *composetypes.Project, svc, key string) string {
	t.Helper()
	v, ok := p.Services[svc].Environment[key]
	if !ok || v == nil {
		return "(unset)"
	}
	return *v
}

func loadWithEnv(spec string, env map[string]string, files stackFileSource) (*composetypes.Project, []string, error) {
	p, err := loadCompose(context.Background(), spec, env)
	if err != nil {
		return nil, nil, err
	}
	notes, err := resolveServiceEnv(context.Background(), p, spec, env, files)
	return p, notes, err
}

// A stack's file is written by a member, and the machine that parses it holds
// the install's secrets: no path in it may be opened there, however it is named.
func TestAComposeFileCannotReadTheAPIsOwnDisk(t *testing.T) {
	const mark = "read-from-the-api"
	t.Setenv("MESHPLOY_TEST_SECRET", mark)
	dir := t.TempDir()
	envFile := filepath.Join(dir, "secret.env")
	other := filepath.Join(dir, "other.yml")
	if err := os.WriteFile(envFile, []byte("SECRET="+mark+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, []byte("services:\n  base:\n    image: "+mark+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, spec := range map[string]string{
		"env_file":          "services:\n  a:\n    image: x\n    env_file: " + envFile + "\n",
		"env_file list":     "services:\n  a:\n    image: x\n    env_file: [{path: " + envFile + ", required: false}]\n",
		"env_file traverse": "services:\n  a:\n    image: x\n    env_file: ../../../.." + envFile + "\n",
		"environ":           "services:\n  a:\n    image: x\n    env_file: /proc/self/environ\n",
		"label_file":        "services:\n  a:\n    image: x\n    label_file: " + envFile + "\n",
		"extends":           "services:\n  a:\n    extends: {file: " + other + ", service: base}\n",
		"include":           "include: [" + other + "]\nservices:\n  a:\n    image: x\n",
		"include env_file":  "include: [{path: " + other + ", env_file: " + envFile + "}]\nservices:\n  a:\n    image: x\n",
		"include no path":   "include: [{env_file: " + envFile + "}]\nservices:\n  a:\n    image: x\n",
	} {
		for source, files := range map[string]stackFileSource{"no files": nil, "sent files": mapFileSource(map[string]string{"x": "y"})} {
			p, notes, err := loadWithEnv(spec, map[string]string{"A": "b"}, files)
			seen := strings.Join(notes, " ")
			if err != nil {
				seen += err.Error()
			}
			if p != nil {
				b, _ := p.MarshalYAML()
				seen += string(b)
			}
			if strings.Contains(seen, mark) {
				t.Errorf("%s (%s) read this machine: %s", name, source, seen)
			}
		}
	}
}

func TestExtendsWithinTheFileStillWorks(t *testing.T) {
	p, _, err := loadWithEnv("services:\n  base:\n    image: web:1\n  a:\n    extends: {service: base}\n", nil, nil)
	if err != nil || p.Services["a"].Image != "web:1" {
		t.Fatalf("%v %+v", err, p)
	}
}

func TestEnvFileComesFromTheStacksFiles(t *testing.T) {
	spec := "services:\n  a:\n    image: x\n    env_file: [./app.env, more.env]\n    environment:\n      OWN: here\n      PASSED:\n"
	files := mapFileSource(map[string]string{"app.env": "A=1\nOWN=file\nURL=http://${HOST}\n", "more.env": "A='2'\n"})
	p, _, err := loadWithEnv(spec, map[string]string{"HOST": "db", "PASSED": "through"}, files)
	if err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]string{"A": "2", "OWN": "here", "URL": "http://db", "PASSED": "through", "HOST": "(unset)"} {
		if got := value(t, p, "a", k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
	if _, _, err := loadWithEnv(spec, nil, nil); err == nil || !strings.Contains(err.Error(), "app.env") {
		t.Errorf("a required env_file that cannot be read should stop the apply: %v", err)
	}
	p, notes, err := loadWithEnv("services:\n  a:\n    image: x\n    env_file: [{path: gone.env, required: false}]\n", nil, files)
	if err != nil || len(notes) != 1 || p == nil {
		t.Errorf("an optional one is only said: %v %v", notes, err)
	}
}

func TestDotEnvIsTheStacksVariables(t *testing.T) {
	spec := "services:\n  a:\n    image: x\n    env_file: .env\n"
	vars := map[string]string{"KEY": "p$ss \"w\"", "URL": "x"}
	p, _, err := loadWithEnv(spec, vars, nil)
	if err != nil || value(t, p, "a", "KEY") != vars["KEY"] || len(p.Services["a"].Environment) != 2 {
		t.Fatalf("%v %v", err, p)
	}
	p, _, err = loadWithEnv(spec, vars, mapFileSource(map[string]string{".env": "URL=committed\nEXTRA=1\n"}))
	if err != nil || value(t, p, "a", "URL") != "x" || value(t, p, "a", "EXTRA") != "1" {
		t.Fatalf("the variables win over a committed .env: %v %v", err, p)
	}
	if _, _, err := loadWithEnv(spec, nil, nil); err == nil {
		t.Error("with neither, the service would start without its settings")
	}
}

func TestOtherFilesAreRefusedByName(t *testing.T) {
	for spec, says := range map[string]string{
		"include: [other.yml]\nservices:\n  a:\n    image: x\n":            "include",
		"services:\n  a:\n    extends: {file: other.yml, service: base}\n": "other.yml",
	} {
		if _, err := loadCompose(context.Background(), spec, nil); err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("%q: %v", spec, err)
		}
	}
}
