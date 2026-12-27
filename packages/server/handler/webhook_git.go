package handler

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// Deploy on push, for every provider that is not a GitHub App: a push finds
// every service tracking that integration, repository and branch. One shape
// for all of them:
//
//	POST /api/v1/webhooks/git/{provider}/{integrationId}
//
// GitHub keeps its own route, because its URL is baked into every App
// manifest already created.
//
// Each provider differs only in how it proves the delivery is genuine and where
// it puts the repository and branch, which is all gitPushEvent covers.

// maxWebhookBody is what is read from a delivery before giving up. A push
// payload is kilobytes; a monorepo's first push with thousands of commits is
// still far under this.
const maxWebhookBody = 10 << 20 // 10 MiB

// unsignedHooks are the connections whose missing secret was logged already.
var unsignedHooks sync.Map

// GitWebhook handles a push from GitLab, Gitea/Forgejo or Bitbucket.
//
// It answers 200 to a genuine delivery it cannot act on - a tag push, an event
// that is not a push. A provider that gets an error retries for hours and
// eventually disables the hook, and none of those are failures worth that. An
// unknown integration, or another provider's, answers as a wrong signature:
// anyone can call this, and what ids exist is not theirs to learn.
func (h *Handler) GitWebhook(w http.ResponseWriter, r *http.Request) {
	provider := strings.ToLower(chi.URLParam(r, "provider"))
	integrationID, err := uuid.Parse(chi.URLParam(r, "integrationId"))
	if err != nil {
		http.Error(w, "invalid integration ID", http.StatusBadRequest)
		return
	}

	integration, err := h.svc.GitIntegrations.GetByID(r.Context(), integrationID)
	// An unknown id, or another provider's, answers as a wrong signature:
	// anyone can call this, and what ids exist is not theirs to learn.
	if err != nil || !strings.EqualFold(integration.Provider, provider) {
		http.Error(w, "invalid signature", http.StatusUnauthorized)
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, maxWebhookBody))
	if err != nil {
		http.Error(w, "failed to read body", http.StatusBadRequest)
		return
	}

	secret := string(integration.WebhookSecret)
	if secret == "" {
		// Nothing to check the delivery against, so anyone who learned the URL
		// could start builds. Refuse until the hook is set up again, saying so:
		// whoever calls already has the connection's URL. Logged once a
		// connection, so a provider retrying all night writes one line.
		if _, seen := unsignedHooks.LoadOrStore(integrationID, true); !seen {
			log.Printf("git webhook %s: the integration has no webhook secret; reconnect it", integrationID)
		}
		http.Error(w, "this integration has no webhook secret; reconnect it", http.StatusUnauthorized)
		return
	}

	event, ok := parseGitPush(provider, r, body, secret)
	if !ok {
		http.Error(w, "invalid signature", http.StatusUnauthorized)
		return
	}
	for _, ref := range event.refs {
		if ref.repo == "" || ref.branch == "" {
			continue
		}
		h.svc.Deployments.FindAndTriggerForPush(r.Context(), integrationID, ref.repo, ref.branch, ref.changed)
		h.svc.Previews.OnRepoEvent(integrationID, ref.repo, true)
	}
	if event.pulls != "" {
		h.svc.Previews.OnRepoEvent(integrationID, event.pulls, false)
	}
	w.WriteHeader(http.StatusOK)
}

// gitPushRef is one repository and branch that was pushed to, with the files
// the push touched where the provider says.
type gitPushRef struct {
	repo, branch string
	changed      []string
}

// gitPushEvent is what a delivery amounts to: the pushed branches. Bitbucket
// sends several in one delivery when several are pushed at once. pulls is the
// repository of a pull request something happened to, instead.
type gitPushEvent struct {
	refs  []gitPushRef
	pulls string
}

// parseGitPush verifies the delivery and reads the branches out of it. The
// second return is false only when the delivery cannot be trusted; a push that
// is genuine but uninteresting comes back true with no refs.
func parseGitPush(provider string, r *http.Request, body []byte, secret string) (gitPushEvent, bool) {
	switch provider {
	case "gitlab":
		// GitLab sends the secret back as a plain header rather than signing
		// the body, so this is a comparison, not a verification - in constant
		// time, since it is a credential.
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Gitlab-Token")), []byte(secret)) != 1 {
			return gitPushEvent{}, false
		}
		event := r.Header.Get("X-Gitlab-Event")
		if !strings.EqualFold(event, "Push Hook") && !strings.EqualFold(event, "Merge Request Hook") {
			return gitPushEvent{}, true
		}
		var p struct {
			Ref     string `json:"ref"`
			Project struct {
				PathWithNamespace string `json:"path_with_namespace"`
			} `json:"project"`
			Commits []commitFiles `json:"commits"`
		}
		if err := json.Unmarshal(body, &p); err != nil {
			return gitPushEvent{}, true
		}
		if !strings.EqualFold(event, "Push Hook") {
			return gitPushEvent{pulls: p.Project.PathWithNamespace}, true
		}
		return gitPushEvent{refs: []gitPushRef{{p.Project.PathWithNamespace, branchFromRef(p.Ref), changedFiles(p.Commits)}}}, true

	case "gitea":
		// Gitea signs the body with HMAC-SHA256, hex, no prefix. Forgejo - and
		// so Codeberg - sends the same delivery under its own header names as
		// well, which is why both are accepted.
		sig := r.Header.Get("X-Gitea-Signature")
		if sig == "" {
			sig = r.Header.Get("X-Forgejo-Signature")
		}
		if !validHexHMAC(sig, body, secret) {
			return gitPushEvent{}, false
		}
		event := r.Header.Get("X-Gitea-Event")
		if event == "" {
			event = r.Header.Get("X-Forgejo-Event")
		}
		if !strings.EqualFold(event, "push") && !strings.EqualFold(event, "pull_request") {
			return gitPushEvent{}, true
		}
		var p struct {
			Ref        string `json:"ref"`
			Repository struct {
				FullName string `json:"full_name"`
			} `json:"repository"`
			Commits []commitFiles `json:"commits"`
		}
		if err := json.Unmarshal(body, &p); err != nil {
			return gitPushEvent{}, true
		}
		if !strings.EqualFold(event, "push") {
			return gitPushEvent{pulls: p.Repository.FullName}, true
		}
		return gitPushEvent{refs: []gitPushRef{{p.Repository.FullName, branchFromRef(p.Ref), changedFiles(p.Commits)}}}, true

	case "bitbucket":
		// Bitbucket signs with HMAC-SHA256 under the WebSub spelling,
		// "sha256=<hex>", the same shape GitHub uses.
		if !validateGitHubSignature(r.Header.Get("X-Hub-Signature"), body, secret) {
			return gitPushEvent{}, false
		}
		if !strings.EqualFold(r.Header.Get("X-Event-Key"), "repo:push") {
			return gitPushEvent{}, true
		}
		var p struct {
			Repository struct {
				FullName string `json:"full_name"`
			} `json:"repository"`
			Push struct {
				Changes []struct {
					New struct {
						Type string `json:"type"`
						Name string `json:"name"`
					} `json:"new"`
				} `json:"changes"`
			} `json:"push"`
		}
		if err := json.Unmarshal(body, &p); err != nil {
			return gitPushEvent{}, true
		}
		// One delivery can carry several branches, and a deleted branch comes
		// through with an empty "new".
		var refs []gitPushRef
		for _, c := range p.Push.Changes {
			if c.New.Type != "branch" {
				continue
			}
			// Bitbucket's push payload names no files, so every push on a
			// watched branch builds whatever the watched paths say.
			refs = append(refs, gitPushRef{p.Repository.FullName, c.New.Name, nil})
		}
		return gitPushEvent{refs: refs}, true
	}
	return gitPushEvent{}, false
}

// validHexHMAC checks a bare hex HMAC-SHA256 of the body.
func validHexHMAC(sig string, body []byte, secret string) bool {
	if sig == "" || secret == "" {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	want := hex.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(want), []byte(sig))
}
