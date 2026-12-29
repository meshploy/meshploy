package cmd

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// meshploy apply carries the files a manifest's configs and secrets name by
// file:, read relative to the manifest, keyed by the path as written.
func TestManifestFilesReadsConfigAndSecretFiles(t *testing.T) {
	dir := t.TempDir()
	write := func(rel, content string) {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("keycloak/realm.json", `{"realm":"pf"}`)
	write("secrets/api.txt", "s3cret")
	manifest := []byte(`
services:
  keycloak:
    image: quay.io/keycloak/keycloak:26.0
configs:
  realm:
    file: ./keycloak/realm.json
  inline:
    content: "not a file"
secrets:
  api:
    file: secrets/api.txt
`)
	files, err := manifestFiles(filepath.Join(dir, "compose.yml"), manifest)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"./keycloak/realm.json": `{"realm":"pf"}`, "secrets/api.txt": "s3cret"}
	if !reflect.DeepEqual(files, want) {
		t.Errorf("files = %v", files)
	}

	// A missing file stops the apply, as it stops docker compose.
	missing := []byte("configs:\n  gone:\n    file: ./gone.json\n")
	if _, err := manifestFiles(filepath.Join(dir, "compose.yml"), missing); err == nil {
		t.Error("a missing file was not reported")
	}
}

// A service's env_file is sent too. One that may be missing does not stop the
// apply, and neither does .env, which the stack's variables stand for.
func TestManifestFilesReadsEnvFiles(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "app.env"), []byte("A=1"), 0o600); err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(dir, "compose.yml")
	files, err := manifestFiles(manifest, []byte("services:\n  a:\n    env_file: ./app.env\n  b:\n    env_file: [.env, {path: maybe.env, required: false}]\n"))
	if err != nil || !reflect.DeepEqual(files, map[string]string{"./app.env": "A=1"}) {
		t.Errorf("%v %v", files, err)
	}
	if _, err := manifestFiles(manifest, []byte("services:\n  a:\n    env_file: [gone.env]\n")); err == nil {
		t.Error("a required one that is missing was not reported")
	}
}
