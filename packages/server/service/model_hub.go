package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// modelHub reads a repository's file list from Hugging Face. It is the one
// address about models the API itself connects to, and it is fixed: a file's
// own address is only ever opened by the fetcher, in the project's namespace.
type modelHub struct {
	base   string
	client *http.Client
}

const huggingFace = "https://huggingface.co"

func newModelHub(base string) *modelHub {
	h := &modelHub{base: base}
	h.client = &http.Client{
		Timeout: 20 * time.Second,
		// A renamed repository redirects to its new name, on the same host.
		// Nothing else is followed.
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if req.URL.Scheme+"://"+req.URL.Host != h.base || !strings.HasPrefix(req.URL.Path, "/api/models/") || len(via) > 3 {
				return errors.New("Hugging Face sent us to another address")
			}
			return nil
		},
	}
	return h
}

// ErrModelNeedsToken is a repository that is private, or whose terms have to
// be accepted first. Hugging Face says the same of one that does not exist.
var ErrModelNeedsToken = errors.New("Hugging Face will not show this repository without a token: it is private, its terms have to be accepted there first, or it does not exist")

// ErrModelNoAccess is a repository the token given does not open.
var ErrModelNoAccess = errors.New("this token does not open the repository: accept its terms on Hugging Face with the token's account, or give the token the right to read it")

// RepoFile is one file of a repository, at a commit.
type RepoFile struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
	// SHA256 is listed for large files alone.
	SHA256   string `json:"sha256,omitempty"`
	RunsCode bool   `json:"runs_code,omitempty" doc:"Loading it can run code that was put in it"`
}

// RepoRevision is a repository as it was at one commit.
type RepoRevision struct {
	Repo     string     `json:"repo"`
	Revision string     `json:"revision"`
	License  string     `json:"license"`
	Gated    bool       `json:"gated"`
	Files    []RepoFile `json:"files"`
}

var (
	repoName     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,95}(/[A-Za-z0-9][A-Za-z0-9._-]{0,95})?$`)
	repoRevision = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,199}$`)
	commitHash   = regexp.MustCompile(`^[0-9a-f]{40}$`)
	sha256Hex    = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// lookup lists repo's files at revision, a branch, a tag or a commit.
func (h *modelHub) lookup(ctx context.Context, repo, revision, token string) (*RepoRevision, error) {
	repo = strings.Trim(strings.TrimPrefix(strings.TrimSpace(repo), huggingFace+"/"), "/")
	if revision = strings.TrimSpace(revision); revision == "" {
		revision = "main"
	}
	if !repoName.MatchString(repo) || strings.Contains(repo, "..") {
		return nil, fmt.Errorf("%q is not a Hugging Face repository name, such as fal/AuraFace-v1", repo)
	}
	if !repoRevision.MatchString(revision) || strings.Contains(revision, "..") {
		return nil, fmt.Errorf("%q is not a branch, a tag or a commit", revision)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		h.base+"/api/models/"+repo+"/revision/"+url.PathEscape(revision)+"?blobs=true", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "meshploy")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := h.client.Do(req)
	if err != nil {
		return nil, errors.New("Hugging Face could not be reached")
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, needsAccess(token)
	case resp.StatusCode == http.StatusNotFound:
		return nil, fmt.Errorf("Hugging Face has no %s at %s", repo, revision)
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("Hugging Face answered %d", resp.StatusCode)
	}
	var raw struct {
		ID       string `json:"id"`
		SHA      string `json:"sha"`
		Gated    any    `json:"gated"`
		CardData struct {
			License any `json:"license"`
		} `json:"cardData"`
		Siblings []struct {
			Name string `json:"rfilename"`
			Size int64  `json:"size"`
			LFS  *struct {
				SHA256 string `json:"sha256"`
				Size   int64  `json:"size"`
			} `json:"lfs"`
		} `json:"siblings"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(&raw); err != nil {
		return nil, errors.New("Hugging Face's answer could not be read")
	}
	if !commitHash.MatchString(raw.SHA) || !repoName.MatchString(raw.ID) {
		return nil, errors.New("Hugging Face's answer names no commit")
	}
	out := &RepoRevision{Repo: raw.ID, Revision: raw.SHA, Files: []RepoFile{}}
	if gated, isBool := raw.Gated.(bool); raw.Gated != nil && (!isBool || gated) {
		out.Gated = true // false, or how access is given: "auto", "manual"
	}
	if license, ok := raw.CardData.License.(string); ok {
		out.License = license
	}
	for _, s := range raw.Siblings {
		f := RepoFile{Path: s.Name, Size: s.Size, RunsCode: RunsCode(s.Name)}
		if s.LFS != nil && sha256Hex.MatchString(s.LFS.SHA256) {
			f.SHA256, f.Size = s.LFS.SHA256, s.LFS.Size
		}
		if modelPath(f.Path) == nil {
			out.Files = append(out.Files, f)
		}
	}
	return out, nil
}

func needsAccess(token string) error {
	if token == "" {
		return ErrModelNeedsToken
	}
	return ErrModelNoAccess
}

// mayRead asks for a file without downloading it, which is the only way to
// know whether an account has a gated repository's terms accepted.
func (h *modelHub) mayRead(ctx context.Context, repo, revision, path, token string) error {
	if token == "" {
		return ErrModelNeedsToken
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, h.fileURL(repo, revision, path), nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "meshploy")
	req.Header.Set("Authorization", "Bearer "+token)
	client := &http.Client{Timeout: h.client.Timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return errors.New("Hugging Face could not be reached")
	}
	resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return ErrModelNoAccess
	}
	return nil
}

// account is whose token it is, or why it is no use.
func (h *modelHub) account(ctx context.Context, token string) (string, error) {
	if token == "" || strings.ContainsAny(token, " \t\r\n") {
		return "", errors.New("paste a Hugging Face token, which starts with hf_")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, h.base+"/api/whoami-v2", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "meshploy")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := h.client.Do(req)
	if err != nil {
		return "", errors.New("Hugging Face could not be reached")
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return "", errors.New("Hugging Face does not accept this token")
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("Hugging Face answered %d", resp.StatusCode)
	}
	var who struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&who); err != nil {
		return "", errors.New("Hugging Face's answer could not be read")
	}
	return who.Name, nil
}

// fileURL is where a file of a repository is downloaded from.
func (h *modelHub) fileURL(repo, revision, path string) string {
	parts := strings.Split(path, "/")
	for i := range parts {
		parts[i] = url.PathEscape(parts[i])
	}
	return h.base + "/" + repo + "/resolve/" + revision + "/" + strings.Join(parts, "/")
}
