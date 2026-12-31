package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/meshploy/apps/cli/internal/migrate"
	"github.com/meshploy/apps/cli/internal/migrate/dokploy"
	"github.com/meshploy/apps/cli/internal/migrate/journal"
	"github.com/meshploy/apps/cli/internal/setup"
	"github.com/meshploy/packages/client"
	"github.com/meshploy/packages/hostagent"
)

// hostRunRequest does one request's work and returns the result to write:
// the file name under state/migrate/, its contents, and its permissions.
// A seam for tests.
var hostRunRequest = func(req hostagent.Request) (file string, body []byte, perm os.FileMode, err error) {
	now := time.Now()
	switch req.Type {
	case hostagent.RequestMigrateDetect:
		src, err := dokploy.CollectDetect(migrate.ExecRunner{})
		if err != nil && !src.Detection.Dokploy {
			return "", nil, 0, err
		}
		plan := dokploy.BuildPlan(src.Machine(), now)
		body, err := json.Marshal(map[string]any{"generated_at": plan.GeneratedAt, "detection": plan.Detection,
			"edge": plan.Edge, "resources": plan.Resources, "mode": plan.Mode})
		return hostagent.DetectFile, body, 0o644, err
	case hostagent.RequestMigratePrepare:
		body, err := runMigratePrepare()
		return hostagent.PrepareFile, body, 0o600, err
	case hostagent.RequestMigrateMove:
		body, err := runMigrateMove(req.Args["group"])
		return hostagent.MoveFile, body, 0o600, err
	case hostagent.RequestMigrateCutover:
		body, err := runMigrateCutover(req.Args["edge_first"] == "true")
		return hostagent.CutoverFile, body, 0o600, err
	case hostagent.RequestMigrateFinish:
		body, err := runMigrateFinish(req.Args["volumes"] == "true", req.Args["plan"] == "true")
		return hostagent.FinishFile, body, 0o600, err
	case hostagent.RequestMigrateRollback:
		body, err := runMigrateRollback(req.Args["group"])
		return hostagent.RollbackFile, body, 0o600, err
	case hostagent.RequestMigrateCredential:
		body, err := takeMigrationCredential()
		// Kept beside the plan, readable by root only: it is a credential that
		// can act on the whole organisation until finish revokes it.
		return migrateCredentialFile, body, 0o600, err
	case hostagent.RequestDomainApply:
		body, err := runDomainApplyRequest(req.Args["dry_run"] == "true")
		// Base domains and their DNS modes: no secret, but it names what this
		// gateway serves, so it follows the other results and stays root-only.
		return hostagent.DomainApplyFile, body, 0o600, err
	case hostagent.RequestServerUpgrade:
		body, err := queueServerUpgrade(req)
		return hostagent.ServerUpgradeFile, body, 0o644, err
	case hostagent.RequestRegistryGC:
		body, err := runRegistryGC()
		return hostagent.RegistryGCFile, body, 0o644, err
	case hostagent.RequestClusterSettings:
		settings, ok := hostagent.ParseK3sSettings(req.Args)
		if !ok {
			return "", nil, 0, errors.New("patches at night are true or false, and their hour from 0 to 23")
		}
		body, err := json.Marshal(settings)
		return hostagent.K3sSettingsFile, body, 0o644, err
	case hostagent.RequestClusterUpgrade:
		body, err := launchRequestedK3s(req)
		return hostagent.K3sUpgradeFile, body, 0o644, err
	case hostagent.RequestMigratePlan:
		src, err := dokploy.Collect(migrate.ExecRunner{})
		if err != nil {
			return "", nil, 0, err
		}
		if !src.Detection.Dokploy {
			return "", nil, 0, fmt.Errorf("Dokploy was not found on this server")
		}
		if !src.Detection.Supported {
			return "", nil, 0, fmt.Errorf("cannot plan: %s", src.Detection.SupportNote)
		}
		body, err := json.Marshal(dokploy.BuildPlan(src, now))
		// Names of apps, domains and paths: readable by root only.
		return hostagent.PlanFile, body, 0o600, err
	}
	return "", nil, 0, fmt.Errorf("unknown request type %q", req.Type)
}

// requestRunner takes requests from the inbox, one of each type at a time.
type requestRunner struct {
	mu      sync.Mutex
	running map[string]bool
	wg      sync.WaitGroup
}

// check starts every waiting request whose type is not already running.
// report is called with the result of each request as it finishes.
func (rr *requestRunner) check(report func(hostagent.Task)) {
	inbox := hostagent.InboxDir(hostDir)
	entries, err := os.ReadDir(inbox)
	if err != nil {
		return
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for _, e := range entries {
		path := filepath.Join(inbox, e.Name())
		if e.Name()[0] == '.' {
			continue // a request still being written, under a temporary name
		}
		if e.Name() == hostagent.CredentialFile {
			continue // the migration's token, taken by the request that needs it
		}
		if e.Name() == filepath.Base(hostagent.EdgeDesiredFile) {
			continue // the domain set the API wants served, read by the apply that puts it in service
		}
		if e.Name() == filepath.Base(hostagent.DNSCredentialsFile) {
			continue // the DNS providers' tokens, taken by the same apply
		}
		if e.Name() == filepath.Base(hostagent.DNSSetupFile) {
			continue // the DNS provider given at install, taken by the API with the first account
		}
		if e.Name() == filepath.Base(hostagent.BackupFile) {
			continue // the API says a backup runs, read before an upgrade of k3s
		}
		req, err := hostagent.ReadRequestFile(path)
		if err != nil {
			// Not a request the agent will ever run: take it out of the way.
			_ = os.Remove(path)
			report(hostagent.Task{Error: "discarded " + e.Name() + ": " + err.Error(), At: time.Now().UTC()})
			continue
		}
		if cutByK3s[req.Type] != "" && noK3sUpgrade() != nil {
			continue // left in the inbox until the upgrade of k3s is over
		}
		rr.mu.Lock()
		busy := rr.running[req.Type]
		if !busy {
			rr.running[req.Type] = true
		}
		rr.mu.Unlock()
		if busy {
			continue // left in the inbox until the one running finishes
		}
		if err := os.Remove(path); err != nil {
			rr.done(req.Type)
			continue
		}
		rr.wg.Add(1)
		go func() {
			defer rr.wg.Done()
			defer rr.done(req.Type)
			report(runHostRequest(req))
		}()
	}
}

func (rr *requestRunner) done(kind string) {
	rr.mu.Lock()
	delete(rr.running, kind)
	rr.mu.Unlock()
}

// runHostRequest runs one request and records its status and result.
func runHostRequest(req hostagent.Request) hostagent.Task {
	status := hostagent.RequestStatus{ID: req.ID, Type: req.Type, State: hostagent.RequestRunning,
		RequestedBy: req.RequestedBy, StartedAt: time.Now().UTC()}
	statusPath := filepath.Join(hostagent.RequestsDir(hostDir), req.ID+".json")
	_ = os.MkdirAll(hostagent.RequestsDir(hostDir), 0o755)
	_ = writeHostJSON(statusPath, status)

	file, body, perm, err := hostRunRequest(req)
	if err == nil {
		if mkErr := os.MkdirAll(hostagent.MigrateDir(hostDir), 0o755); mkErr != nil {
			err = mkErr
		} else {
			err = writeFileAtomic(filepath.Join(hostagent.MigrateDir(hostDir), file), body, perm)
		}
	}

	finished := time.Now().UTC()
	status.FinishedAt = &finished
	status.State = hostagent.RequestSucceeded
	if err != nil {
		status.State, status.Error = hostagent.RequestFailed, clipLine(err.Error())
	}
	// An upgrade of k3s this started may have been refused already, and said why.
	if said, _ := hostagent.ReadRequestStatus(hostagent.Local(hostDir), req.ID); said == nil || said.State != hostagent.RequestFailed {
		_ = writeHostJSON(statusPath, status)
	}
	return hostagent.Task{OK: err == nil, Error: status.Error, At: finished}
}

// migrateCredentialFile is where the agent keeps the migration's token, under
// state/migrate/. The API mounts state/ read-only, so what the agent writes
// here it cannot read back.
const migrateCredentialFile = "dokploy-credential.json"

// errNoCredentialLeft is an inbox with no credential waiting in it.
var errNoCredentialLeft = errors.New("no credential was left for this request")

// writeMigrationCredential keeps a credential where the stages read it, as
// the credential request's own result is kept: root only.
func writeMigrationCredential(body []byte) error {
	if err := os.MkdirAll(hostagent.MigrateDir(hostDir), 0o755); err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(hostagent.MigrateDir(hostDir), migrateCredentialFile), body, 0o600)
}

// takeMigrationCredential consumes the token the API left in the inbox and
// checks the API accepts it, so a credential that would fail later fails now,
// while somebody is watching.
func takeMigrationCredential() ([]byte, error) {
	cred, err := hostagent.TakeCredential(hostDir)
	if err != nil {
		return nil, err
	}
	if cred == nil {
		return nil, errNoCredentialLeft
	}
	if _, err := client.New(cred.BaseURL, cred.Token).ListOrgs(); err != nil {
		return nil, fmt.Errorf("the API did not accept the migration credential: %w", err)
	}
	return json.Marshal(cred)
}

// runMigratePrepare builds the Meshploy side of a confirmed plan.
//
// Stage 1 touches nothing of Dokploy's: it creates projects, workloads and
// routes, all inert, so it can be run, interrupted and run again while Dokploy
// keeps serving.
func runMigratePrepare() ([]byte, error) {
	releaseK3s, err := keepK3sOut()
	if err != nil {
		return nil, err
	}
	defer releaseK3s()
	plan, choices, err := setup.ReadConfirmedPlan()
	if err != nil {
		return nil, err
	}
	if plan == nil {
		return nil, fmt.Errorf("no confirmed migration plan on this server: review and confirm one first")
	}
	// A migration that creates most of an application is worse than one that
	// will not start, so what this stage cannot carry yet stops it here.
	if missing := dokploy.Unsupported(*plan); len(missing) > 0 {
		return nil, fmt.Errorf("this plan needs what stage 1 does not carry yet:\n  %s", strings.Join(missing, "\n  "))
	}

	cred, err := readMigrationCredential()
	if err != nil {
		return nil, err
	}
	// Re-read Dokploy now rather than trusting the plan: it holds no secrets by
	// design, and the server may have changed since the plan was made.
	src, err := dokploy.Collect(migrate.ExecRunner{})
	if err != nil {
		return nil, err
	}

	j, err := journal.Open(setup.MigrationDir())
	if err != nil {
		return nil, err
	}
	defer j.Close()

	api := dokploy.ClientAPI{C: client.New(cred.BaseURL, cred.Token), OrgID: cred.OrgID}
	// Where locally built images are carried to. An install without a built-in
	// registry leaves images as they are, which is right for a server whose
	// images all came from registries and honest for one whose did not: the
	// failure is then a pull that cannot find the image, not a silent rewrite.
	registry, err := api.BuiltinRegistry()
	if err != nil {
		return nil, err
	}

	// The console follows the stages through this summary, so prepare publishes
	// one too - it is the stage that decides whether anything can move at all.
	defer func() {
		status := dokploy.Progress(*plan, j, time.Now())
		if body, mErr := json.Marshal(status); mErr == nil {
			_ = writeFileAtomic(filepath.Join(hostagent.MigrateDir(hostDir), hostagent.StatusFile), body, 0o644)
		}
	}()

	answers := map[string]map[string]string{}
	if choices != nil {
		answers = choices.Decisions
	}
	result, err := dokploy.Prepare(dokploy.PrepareDeps{
		Plan:    *plan,
		Answers: answers,
		Source:  src,
		API:     api,
		Journal: j,
		Images:  &dokploy.ImageMover{Runner: migrate.ExecRunner{}, Registry: registry, Journal: j},
	})
	if err != nil {
		return nil, err
	}
	body, marshalErr := json.Marshal(result)
	if len(result.Failures) > 0 {
		// Reported as a failure so the console does not show a green stage that
		// created half a server, but the result is still written.
		_ = writeFileAtomic(filepath.Join(hostagent.MigrateDir(hostDir), hostagent.PrepareFile), body, 0o600)
		return nil, fmt.Errorf("%d of %d steps failed; the first was: %s",
			len(result.Failures), result.Created+len(result.Failures), result.Failures[0])
	}
	return body, marshalErr
}

// readMigrationCredential reads the token the agent took from the inbox.
func readMigrationCredential() (*hostagent.Credential, error) {
	// The console's first Prepare leaves the migration's credential in the
	// inbox beside the request: taken and kept here before it is read.
	if body, err := takeMigrationCredential(); err == nil {
		if err := writeMigrationCredential(body); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, errNoCredentialLeft) {
		return nil, err
	}
	b, err := os.ReadFile(filepath.Join(hostagent.MigrateDir(hostDir), migrateCredentialFile))
	if os.IsNotExist(err) {
		return nil, fmt.Errorf("this server has no migration credential yet: press Prepare on the console's Migration page, which issues one")
	}
	if err != nil {
		return nil, err
	}
	var cred hostagent.Credential
	if err := json.Unmarshal(b, &cred); err != nil {
		return nil, err
	}
	if cred.Token == "" || cred.OrgID == "" {
		return nil, fmt.Errorf("the stored migration credential is incomplete")
	}
	return &cred, nil
}

// runDomainApply puts the domain set the API left in the inbox into service.
//
// The API can write that file and nothing else: it has no root on the host and
// no Docker socket, so it cannot write the Caddyfile, the zone files, or
// restart what reads them. Leaving a snapshot there changes nothing until this
// request asks for it, which is what keeps "the API decided" and "the gateway's
// edge changed" two separate, visible events.
//
// The snapshot is data the API chose the contents of, so it is validated here
// like any other request: Render refuses a domain name carrying Caddy or zone
// syntax rather than writing it into the configuration of the thing that serves
// this machine.
func runDomainApplyRequest(dryRun bool) ([]byte, error) {
	desired, err := hostagent.ReadDesiredEdgeSnapshot(hostagent.Local(hostDir))
	if os.IsNotExist(err) {
		return nil, fmt.Errorf("no domain set was left at %s", hostagent.EdgeDesiredFile)
	}
	if err != nil {
		return nil, err
	}

	// Taken whatever happens next: a token left in the inbox would wait there
	// for whichever apply comes after, in a file nothing else cleans up. A
	// dry run writes nothing, so it leaves them for the apply that does.
	var creds hostagent.DNSCredentials
	if !dryRun {
		if creds, err = hostagent.TakeDNSCredentials(hostDir); err != nil {
			return nil, err
		}
	}

	var log strings.Builder
	if err := applyEdgeSnapshot(&log, *desired, creds, dryRun, true); err != nil {
		return nil, fmt.Errorf("%w\n%s", err, log.String())
	}
	if !dryRun {
		// What is actually installed, for the console to read back. Written
		// only once the edge is serving it, so state/ never claims something
		// the gateway is not doing.
		if err := hostagent.WriteEdgeSnapshot(hostDir, *desired); err != nil {
			return nil, err
		}
	}
	return json.Marshal(map[string]any{
		"applied_at": time.Now().UTC(),
		"dry_run":    dryRun,
		"domains":    desired.Domains,
		"log":        log.String(),
	})
}

// queueServerUpgrade leaves an upgrade request for this server's updater, as
// the console does on a gateway; the host agent's launcher starts it. Only
// with the updater on, which is what says upgrades may run here.
func queueServerUpgrade(req hostagent.Request) ([]byte, error) {
	channel := req.Args["channel"]
	if channel == "" {
		channel = currentUpgradeChannel()
	}
	if channel != channelStable && channel != channelEdge {
		return nil, fmt.Errorf("unknown channel %q: stable or edge", channel)
	}
	if !fileExists(filepath.Join(upgradeStateDir(), upgradeEnabledFile)) {
		return nil, errors.New("the updater is off on this server: turn it on with sudo meshploy updater start")
	}
	if fileExists(filepath.Join(upgradeInboxDir(), upgradeRequestFile)) {
		return nil, errors.New("an upgrade is already waiting to start")
	}
	up := upgradeRequest{ID: req.ID, Channel: channel, RequestedBy: req.RequestedBy, RequestedAt: req.RequestedAt.UTC().Format(time.RFC3339)}
	b, err := json.Marshal(up)
	if err != nil {
		return nil, err
	}
	if err := writeFileAtomic(filepath.Join(upgradeInboxDir(), upgradeRequestFile), b, 0o644); err != nil {
		return nil, err
	}
	return json.Marshal(map[string]string{"queued": req.ID, "channel": channel})
}
