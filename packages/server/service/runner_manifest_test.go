package service

import (
	"testing"

	"github.com/meshploy/packages/db"
)

// A runners App may manage the organisation's self-hosted runners and nothing
// else: no code, no events, no webhook.
func TestARunnersAppAsksOnlyForRunners(t *testing.T) {
	perms, events, hook := gitHubAppManifest(db.GitPurposeRunners)
	if len(perms) != 2 || perms["organization_self_hosted_runners"] != "write" || perms["metadata"] != "read" {
		t.Fatalf("permissions %v", perms)
	}
	if len(events) != 0 || hook {
		t.Fatalf("events %v, webhook %v: a runners App receives nothing", events, hook)
	}
	perms, events, hook = gitHubAppManifest("")
	if perms["contents"] != "read" || len(events) != 2 || events[0] != "push" || events[1] != "pull_request" || !hook {
		t.Fatalf("a build App reads code and receives pushes and pull requests: %v %v %v", perms, events, hook)
	}
}
