package dokploy

import (
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/meshploy/apps/cli/internal/migrate"
	"github.com/meshploy/apps/cli/internal/migrate/journal"
)

// sealed is "DB_HOST=shop-db-stu901\nTOKEN=${{project.TOKEN}}" as Node's crypto
// seals it the way Dokploy does, under the secret "s3cret-for-the-test".
const sealed = "enc:v1:BwcHBwcHBwcHBwcH9Ydgemf/aySjBBvDR0l2VKfDIcTAEFK2jRLldJ5ZKODwF7/v/igNjogsod23UCN/vBcX99h90muAMyZwkPQB"

func secretReply(name string) string {
	return "docker exec dokploy.1.x sh -c " + readSecretScript + " sh " + name
}

func TestDokploysEncryptedColumnsAreRead(t *testing.T) {
	restoredKeysFile = filepath.Join(t.TempDir(), "none")
	rows := func() map[string][]Row {
		return map[string][]Row{"application": {{"applicationId": "a1", "env": sealed, "name": "plain"}}}
	}
	for name, c := range map[string]struct {
		runner    *fakeRunner
		docker    migrate.Docker
		container string
		opens     bool
	}{
		"auth secret":       {&fakeRunner{replies: map[string]string{secretReply("BETTER_AUTH_SECRET"): "s3cret-for-the-test\n"}}, migrate.Docker{}, "dokploy.1.x", true},
		"encryption key":    {&fakeRunner{replies: map[string]string{secretReply("ENCRYPTION_KEY"): "s3cret-for-the-test", secretReply("BETTER_AUTH_SECRET"): "other"}}, migrate.Docker{}, "dokploy.1.x", true},
		"stopped, variable": {&fakeRunner{}, migrate.Docker{Services: []migrate.SwarmService{{Name: "dokploy", Env: []string{"BETTER_AUTH_SECRET=s3cret-for-the-test"}}}}, "", true},
		"another secret":    {&fakeRunner{replies: map[string]string{secretReply("BETTER_AUTH_SECRET"): "changed"}}, migrate.Docker{}, "dokploy.1.x", false},
	} {
		got := rows()
		decryptRows(got, func() [][]byte { return encryptionKeys(c.runner, c.docker, c.container) })
		env := got["application"][0].Str("env")
		if opened := env == "DB_HOST=shop-db-stu901\nTOKEN=${{project.TOKEN}}"; opened != c.opens {
			t.Errorf("%s: opened=%v", name, opened)
		}
		if !c.opens && (!isEncrypted(env) || got["application"][0].Lines("env") != 0) {
			t.Errorf("%s: an unopened value should stay ciphertext and count as nothing", name)
		}
	}
	// Nothing encrypted, nothing asked.
	decryptRows(map[string][]Row{"application": {{"env": "A=1"}}}, func() [][]byte { t.Error("asked for keys"); return nil })
}

func TestAnEnvFileReadsAsComposeReadsIt(t *testing.T) {
	got := parseEnvFile(`# written by Dokploy
APP_NAME="shop-stack"
PLAIN=one two # a comment
HASH=a#b
QUOTED="say \"hi\" for \$5 \\ now"
REF="http://${PLAIN}:${PORT:-80}"
SINGLE='$NOT ${EXPANDED}'
DOLLARS=a$$b
export EXPORTED=yes
MULTI="line one
line two"
EMPTY=
LAST=end`)
	want := map[string]string{"APP_NAME": "shop-stack", "PLAIN": "one two", "HASH": "a#b", "QUOTED": `say "hi" for $5 \ now`,
		"REF": "http://one two:80", "SINGLE": "$NOT ${EXPANDED}", "DOLLARS": "a$b", "EXPORTED": "yes",
		"MULTI": "line one\nline two", "EMPTY": "", "LAST": "end"}
	if !maps.Equal(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

func TestReferencesResolveAsADeployResolvesThem(t *testing.T) {
	got, err := resolveVariables("URL=\"pg://${{project.USER}}@${{environment.HOST}}/${{NAME}}\"\nNAME=shop # the name\nKEY='a=b'\nCOMPOSE=${LEFT}",
		"USER=acme", "HOST=db")
	want := map[string]string{"URL": "pg://acme@db/shop", "NAME": "shop", "KEY": "a=b", "COMPOSE": "${LEFT}"}
	if err != nil || !maps.Equal(got, want) {
		t.Errorf("%v %q", err, got)
	}
	for block, says := range map[string]string{
		"A=${{project.GONE}}":         "project.GONE",
		"A=${{vault.kv.db#password}}": "vault",
		sealed:                        "encrypted",
	} {
		if v, err := resolveVariables(block, "", ""); err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("%.20s should not resolve: %v %v", block, v, err)
		}
	}
}

func composeSource(row Row, env map[string]string) Source {
	base := Row{"composeId": "c1", "name": "stack", "appName": "shop-stack", "environmentId": "e1", "sourceType": "raw",
		"composeType": "docker-compose", "composeFile": "services:\n  web:\n    image: nginx\n    env_file: .env\n"}
	maps.Copy(base, row)
	return Source{Detection: Detection{Dokploy: true, Supported: true}, ComposeEnv: env, Rows: map[string][]Row{
		"project":     {{"projectId": "p1", "name": "Shop", "env": "TOKEN=t1"}},
		"environment": {{"environmentId": "e1", "projectId": "p1", "name": "production", "isDefault": true}},
		"compose":     {base}}}
}

func TestAComposeAppsVariables(t *testing.T) {
	deployed := "APP_NAME=\"shop-stack\"\nCOMPOSE_PROJECT_NAME=\"shop-stack\"\nA=\"deployed\"\nDOCKER_CONFIG=\"/root/.docker\""
	for name, c := range map[string]struct {
		row  Row
		file string
		want map[string]string
	}{
		"what the last deploy wrote":    {Row{"env": sealed}, deployed, map[string]string{"A": "deployed"}},
		"worked out, with no file":      {Row{"env": "A=${{project.TOKEN}}"}, "", map[string]string{"A": "t1"}},
		"a file Dokploy did not write":  {Row{"env": "A=row"}, "A=committed", map[string]string{"A": "row"}},
		"no .env asked for":             {Row{"env": "A=row", "createEnvFile": false}, "", nil},
		"no .env asked for, one in git": {Row{"env": "A=row", "createEnvFile": false}, "A=committed", map[string]string{"A": "committed"}},
		"a Swarm stack":                 {Row{"env": "A=row", "composeType": "stack"}, deployed, map[string]string{"A": "row"}},
		"a name of Dokploy's, set by hand": {Row{"env": "APP_NAME=mine"},
			"APP_NAME=shop-stack\nCOMPOSE_PROJECT_NAME=shop-stack", map[string]string{"APP_NAME": "shop-stack"}},
	} {
		files := map[string]string{}
		if c.file != "" {
			files["shop-stack"] = c.file
		}
		src := composeSource(c.row, files)
		got, err := composeVariables(src, src.Rows["compose"][0])
		if err != nil || !maps.Equal(got, c.want) {
			t.Errorf("%s: %v %q", name, err, got)
		}
	}
}

// Ciphertext must never reach Meshploy as a value: an app whose variables
// cannot be read asks before it moves.
func TestUnreadableVariablesAsk(t *testing.T) {
	src := composeSource(Row{"env": sealed}, nil)
	plan := BuildPlan(src, time.Now())
	it := item(t, plan, "compose", "c1")
	if it.Verdict != NeedsYou || len(it.Decisions) != 1 || it.Decisions[0].ID != "variables" || it.Decisions[0].Default != "" {
		t.Fatalf("%+v", it)
	}
	spec, ok := PrepareDeps{Plan: plan, Source: src}.stackSpec(it)
	if !ok || len(spec.Variables) != 1 || spec.Variables["APP_NAME"] != "shop-stack" {
		t.Errorf("%v %+v", ok, spec.Variables)
	}
}

func TestLimitsComeAcross(t *testing.T) {
	src := Source{Resources: migrate.Resources{Cores: 4, MemoryMB: 8000}, Docker: migrate.Docker{Services: []migrate.SwarmService{
		{Name: "limited", NanoCPUs: 500_000_000, MemoryBytes: 134217728}, {Name: "free"}}}}
	for name, want := range map[string][2]string{"limited": {"500m", "134217728"}, "free": {"4000m", "8000Mi"}, "never": {"250m", "1024"}} {
		cpu, mem := workloadLimits(src, Row{"appName": name, "cpuLimit": "250000000", "memoryLimit": "1024"})
		if cpu != want[0] || mem != want[1] {
			t.Errorf("%s: %s %s", name, cpu, mem)
		}
	}
	for limit, want := range map[string]string{"134217728": "134217728", "8000Mi": "", "128Mi": "128Mi", "": ""} {
		if got := requestUnder(limit, defaultMemoryRequest); got != want {
			t.Errorf("request under %s: %q", limit, got)
		}
	}
	if requestUnder("50m", defaultCPURequest) != "50m" || requestUnder("500m", defaultCPURequest) != "" {
		t.Error("CPU requests")
	}
}

func TestStorageProvidersAreOnesMeshployTakes(t *testing.T) {
	for _, c := range [][3]string{{"AWS", "https://s3.amazonaws.com/", "s3"}, {"Cloudflare", "https://x.r2.cloudflarestorage.com", "r2"},
		{"Minio", "http://minio:9000", "minio"}, {"DigitalOcean", "https://fra1.digitaloceanspaces.com", "s3"},
		{"Other", "https://s3.eu-central-003.backblazeb2.com", "b2"}, {"", "", "s3"}} {
		spec := storageSpec(Row{"provider": c[0], "endpoint": c[1]})
		if spec.Provider != c[2] || strings.HasSuffix(spec.Endpoint, "/") {
			t.Errorf("%v: %+v", c, spec)
		}
	}
}

// Storage reached through the machine's cloud role has no keys to carry: the
// plan says so, and neither it nor its schedules count as failures.
func TestKeylessStorageStaysBehind(t *testing.T) {
	src := Source{Detection: Detection{Dokploy: true, Supported: true}, Rows: map[string][]Row{
		"project":     {{"projectId": "p1", "name": "Shop"}},
		"environment": {{"environmentId": "e1", "projectId": "p1", "name": "production", "isDefault": true}},
		"postgres":    {{"postgresId": "d1", "name": "db", "appName": "shop-db", "environmentId": "e1", "dockerImage": "postgres:16"}},
		"destination": {{"destinationId": "s1", "name": "role", "accessKey": "", "secretAccessKey": ""}},
		"backup":      {{"backupId": "b1", "databaseType": "postgres", "postgresId": "d1", "destinationId": "s1", "schedule": "0 2 * * *"}},
	}}
	plan := BuildPlan(src, time.Now())
	if item(t, plan, "destination", "s1").Verdict != NotMoved || item(t, plan, "backup", "b1").Verdict != NotMoved {
		t.Fatal("both stay behind")
	}
	j, err := journal.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	api := newFakeAPI()
	out, err := Prepare(PrepareDeps{Plan: plan, Source: src, API: api, Journal: j})
	if err != nil || len(out.Failures) > 0 {
		t.Errorf("%v %v", err, out.Failures)
	}
}

func TestAzureDevopsMovesWithoutItsRepository(t *testing.T) {
	src := composeSource(Row{"sourceType": "azure-devops", "composePath": "docker-compose.yml"}, nil)
	src.ComposeFiles = map[string]string{"shop-stack": "services: {web: {image: nginx}}"}
	src.Rows["application"] = []Row{{"applicationId": "a1", "name": "api", "appName": "shop-api", "environmentId": "e1", "sourceType": "azure-devops"}}
	plan := BuildPlan(src, time.Now())
	if app := item(t, plan, "application", "a1"); len(app.Decisions) != 1 || app.Decisions[0].Default != optImageOnly.ID {
		t.Errorf("%+v", app)
	}
	spec, ok := PrepareDeps{Plan: plan, Source: src}.stackSpec(item(t, plan, "compose", "c1"))
	if !ok || spec.Repo != "" || !strings.Contains(spec.Spec, "nginx") {
		t.Errorf("%v %+v", ok, spec)
	}
}

func TestAServicesEnvFileComesWithIt(t *testing.T) {
	findings, err := checkCompose("services:\n  web:\n    env_file: [.env, ./config/app.env, {path: maybe.env, required: false}, /etc/app.env]\n", nil)
	if err != nil || len(findings) != 3 {
		t.Fatalf("%v %+v", err, findings)
	}
	if findings[0].Blocks || findings[1].Repo != "./config/app.env" || !findings[2].Blocks {
		t.Errorf("%+v", findings)
	}
}

// Dokploy's timer starts its Traefik again every minute. It is turned off with
// the edge, and back on when the edge is put back.
func TestDokploysTimerIsTurnedOffAndBackOn(t *testing.T) {
	old := systemdDir
	t.Cleanup(func() { systemdDir = old })
	systemdDir = t.TempDir()
	runner := &fakeRunner{}
	dir := t.TempDir()
	j, err := journal.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	d := CutoverDeps{Runner: runner, Journal: j}
	if err := d.stopEdgeUnits(); err != nil || len(runner.ran) != 0 {
		t.Fatalf("a server without them is left alone: %v %v", err, runner.ran)
	}
	for _, u := range edgeUnits {
		if err := os.WriteFile(filepath.Join(systemdDir, u), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.stopEdgeUnits(); err != nil || !runner.didRun("systemctl disable --now dokploy-traefik.timer") {
		t.Fatalf("%v %v", err, runner.ran)
	}
	if err := d.restoreEdge(); err != nil {
		t.Fatal(err)
	}
	if !runner.didRun("systemctl enable --now dokploy-traefik.timer") || !runner.didRun("systemctl enable dokploy-traefik.service") {
		t.Errorf("%v", runner.ran)
	}
	if j.Done(edgeUnitStep + edgeUnits[0]) {
		t.Error("a second attempt has to turn it off again")
	}
}

func TestAScrubbedReadingHoldsNoSecret(t *testing.T) {
	const s = "hunter2"
	src := composeSource(Row{"env": "A=" + s, "previewEnv": s, "futureApiToken": s, "labelsSwarm": map[string]any{"x": s}}, map[string]string{"shop-stack": s})
	src.Rows["mount"] = []Row{{"mountId": "m1", "type": "file", "content": s, "composeId": "c1"}}
	src.Rows["certificate"] = []Row{{"certificateId": "x", "privateKey": s, "certificateData": s}}
	src.Rows["destination"] = []Row{{"destinationId": "s1", "encryptionKey": s, "encryptionEnabled": true}}
	out := Scrub(src)
	if out.ComposeEnv != nil || out.Rows["destination"][0]["encryptionEnabled"] != true {
		t.Error("shape")
	}
	for table, rows := range out.Rows {
		for _, r := range rows {
			for k, v := range r {
				if str, _ := v.(string); strings.Contains(str, s) {
					t.Errorf("%s.%s survived", table, k)
				}
				if m, _ := v.(map[string]any); m != nil {
					t.Errorf("%s.%s kept an object", table, k)
				}
			}
		}
	}
}

// The images start a temporary server while they set a database up. A restore
// waits for the one that listens on the pod's address.
func TestARestoreWaitsForTheDatabaseItself(t *testing.T) {
	for name, engine := range engineByLabel {
		if !engine.VolumeOnly && !strings.Contains(engine.Ready, `"$HOSTNAME"`) {
			t.Errorf("%s has no check over the pod's address", name)
		}
	}
	k := &fakeKube{errs: map[string]error{"pg_isready": os.ErrDeadlineExceeded}}
	m := DataMover{Kube: k, PodTimeout: time.Nanosecond}
	if err := m.waitDatabase("shop", "db", engineByLabel["Postgres"]); err == nil {
		t.Error("a database that never answers is an error")
	}
	k.errs = nil
	if err := m.waitDatabase("shop", "db", engineByLabel["Postgres"]); err != nil {
		t.Error(err)
	}
}

// Two domains of one compose app share one takeover file, which names both.
func TestAnAppsDomainsAreTakenOverTogether(t *testing.T) {
	src := composeSource(nil, nil)
	src.Rows["domain"] = []Row{
		{"domainId": "h1", "host": "a.example.com", "path": "/", "port": float64(80), "https": false, "composeId": "c1", "serviceName": "web", "domainType": "compose"},
		{"domainId": "h2", "host": "b.example.com", "path": "/", "port": float64(80), "https": true, "composeId": "c1", "serviceName": "web", "domainType": "compose"},
	}
	plan := BuildPlan(src, time.Now())
	edge, j, dynamic := newEdge(t)
	d := MoveDeps{Plan: plan, Journal: j, Edge: edge, Group: Group{ID: "g1", Members: []GroupMember{{Kind: "compose", ID: "c1", Name: "stack"}}}}
	doms := d.domains()
	if len(doms) != 2 {
		t.Fatalf("%+v", doms)
	}
	for _, dom := range doms {
		if err := d.switchDomain(dom); err != nil {
			t.Fatal(err)
		}
	}
	b, err := os.ReadFile(filepath.Join(dynamic, OverrideFileName("shop-stack")))
	if err != nil || !strings.Contains(string(b), "a.example.com") || !strings.Contains(string(b), "b.example.com") || !strings.Contains(string(b), "redirectScheme") {
		t.Errorf("%v\n%s", err, b)
	}
}

// The edge's own page for a name it has not learned yet is not an answer, but
// an application may give the same page for good.
func TestTheProbeWaitsForTheEdgeToLearnTheName(t *testing.T) {
	asked := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if asked++; asked < 3 {
			http.NotFound(w, nil)
		}
	}))
	defer srv.Close()
	p := HTTPProbe{Addr: srv.Listener.Addr().String(), Window: 5 * time.Second, Interval: time.Millisecond}
	if err := p.Probe("a.example.com"); err != nil || asked != 3 {
		t.Errorf("%v after %d", err, asked)
	}
	asked = -1 << 30
	p.Window = 20 * time.Millisecond
	if err := p.Probe("a.example.com"); err != nil {
		t.Errorf("an application's own 404 is an answer in the end: %v", err)
	}
}
