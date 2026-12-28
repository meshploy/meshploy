package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/meshploy/packages/db"
)

// forge answers as GitLab or Gitea would, from what a test gives it.
type forge struct {
	pages  map[string][]string // path -> one answer a page
	status int
	calls  []string
}

func (f *forge) serve(t *testing.T, provider string) *db.GitIntegration {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scheme, prefix := "Bearer", "/api/v4"
		if provider == "gitea" {
			scheme, prefix = "token", "/api/v1"
		}
		path, ok := strings.CutPrefix(r.URL.EscapedPath(), prefix)
		if !ok || r.Header.Get("Authorization") != scheme+" tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Method != http.MethodGet {
			var in struct{ Body string }
			_ = json.NewDecoder(r.Body).Decode(&in)
			f.calls = append(f.calls, strings.TrimSpace(r.Method+" "+path+" "+in.Body))
			if f.status != 0 {
				w.WriteHeader(f.status)
				return
			}
			fmt.Fprint(w, `{"id":77,"updated_at":"2026-12-27T10:00:00Z"}`)
			return
		}
		if path == "/user" {
			fmt.Fprint(w, `{"id":3}`)
			return
		}
		pages, ok := f.pages[path]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if strings.HasSuffix(path, "/merge_requests") && r.URL.Query().Get("with_labels_details") != "true" {
			t.Error("the list is GitLab's cached one, which can name an old commit")
		}
		page := 1
		fmt.Sscan(r.URL.Query().Get("page"), &page)
		if page > len(pages) {
			fmt.Fprint(w, "[]")
			return
		}
		fmt.Fprint(w, pages[page-1])
	}))
	t.Cleanup(srv.Close)
	return &db.GitIntegration{Provider: provider, AuthMethod: "pat", Name: "ours", BaseURL: srv.URL, InstallationID: "tok"}
}

func forks(pulls []PullRequest) string {
	var out []string
	for _, p := range pulls {
		out = append(out, fmt.Sprintf("%d %s %s %v", p.Number, p.Branch, p.Commit, p.Fork))
	}
	return strings.Join(out, "\n")
}

// Every page is read however short, since a server may cap them, and a merge
// request from another project, or one deleted since, is a fork's.
func TestGitLabMergeRequestsAreAllRead(t *testing.T) {
	f := &forge{pages: map[string][]string{"/projects/group%2Fsub%2Fshop/merge_requests": {
		`[{"iid":4,"source_branch":"a","sha":"aa","source_project_id":1,"target_project_id":1}]`,
		`[{"iid":5,"source_branch":"b","sha":"bb","source_project_id":2,"target_project_id":1},
		  {"iid":6,"source_branch":"c","sha":null,"source_project_id":null,"target_project_id":1}]`,
	}}}
	s, ctx := &GitIntegrationService{}, context.Background()
	gi := f.serve(t, "gitlab")
	pulls, err := s.openPullRequests(ctx, gi, "group/sub/shop")
	if want := "4 a aa false\n5 b bb true\n6 c  true"; err != nil || forks(pulls) != want {
		t.Fatalf("%v\n%s", err, forks(pulls))
	}
	// Taken for an empty list, this would delete every preview.
	if _, err := s.openPullRequests(ctx, gi, "group/other"); err == nil {
		t.Fatal("a project that cannot be read has no list")
	}
}

// A pull request pushed to refs/for names the repository as its own source,
// whoever pushed it, and is as much a stranger's as a fork's.
func TestGiteaPullsFromOutsideAreForks(t *testing.T) {
	f := &forge{pages: map[string][]string{"/repos/acme/shop/pulls": {
		`[{"number":1,"head":{"ref":"a","sha":"aa","repo_id":7},"base":{"repo_id":7}}]`,
		`[{"number":2,"head":{"ref":"b","sha":"bb","repo_id":8},"base":{"repo_id":7}}]`,
		`[{"number":3,"head":{"ref":"refs/pull/3/head","sha":"cc","repo_id":7},"base":{"repo_id":7}}]`,
	}}}
	pulls, err := (&GitIntegrationService{}).openPullRequests(context.Background(), f.serve(t, "gitea"), "acme/shop")
	if want := "1 a aa false\n2 b bb true\n3 refs/pull/3/head cc true"; err != nil || forks(pulls) != want {
		t.Fatalf("%v\n%s", err, forks(pulls))
	}
}

// The comment taken back is the token owner's own, and never one another
// person wrote the marker in; what the provider refuses is told apart.
func TestTokenCommentsAreTheOwnersOwn(t *testing.T) {
	const marker = "<!-- mark -->"
	for _, c := range []struct{ provider, person, list, one, edit string }{
		{"gitlab", "author", "/projects/acme%2Fshop/merge_requests/12/notes", "/projects/acme%2Fshop/merge_requests/12/notes/8", "PUT"},
		{"gitea", "user", "/repos/acme/shop/issues/12/comments", "/repos/acme/shop/issues/comments/8", "PATCH"},
	} {
		t.Run(c.provider, func(t *testing.T) {
			another := fmt.Sprintf(`[{"id":5,"body":"<!-- mark -->\nother","%s":{"id":4}}]`, c.person)
			f := &forge{pages: map[string][]string{c.list: {another}}}
			gi, ctx := f.serve(t, c.provider), context.Background()
			comments := tokenComments{git: &GitIntegrationService{}}
			put := func(id int64) error {
				_, _, err := comments.put(ctx, gi, "acme/shop", 12, id, marker, "hello")
				return err
			}
			last := func() string { return f.calls[len(f.calls)-1] }

			id, at, err := comments.put(ctx, gi, "acme/shop", 12, 0, marker, "hello")
			if err != nil || id != 77 || at.IsZero() || last() != "POST "+c.list+" hello" {
				t.Fatalf("%d %v %v %s", id, at, err, last())
			}
			f.pages[c.list] = append(f.pages[c.list], fmt.Sprintf(`[{"id":8,"body":"<!-- mark -->\nold","%s":{"id":3}}]`, c.person))
			if err := put(0); err != nil || last() != c.edit+" "+c.one+" hello" {
				t.Fatalf("%v %s", err, last())
			}
			if err := comments.remove(ctx, gi, "acme/shop", 12, 8); err != nil || last() != "DELETE "+c.one {
				t.Fatalf("%v %s", err, last())
			}
			f.status = http.StatusNotFound
			if err := put(8); !errors.Is(err, errCommentGone) {
				t.Fatal(err)
			}
			f.status = http.StatusForbidden
			if err := put(8); !errors.As(err, new(commentRefused)) {
				t.Fatal(err)
			}
			f.status = http.StatusBadGateway
			if err := put(8); err == nil || errors.As(err, new(commentRefused)) || errors.Is(err, errCommentGone) {
				t.Fatal(err)
			}
		})
	}
}

// Gitea lists an organization's repositories bare and a search's wrapped, and
// a page shorter than asked for is not the last.
func TestGiteaRepositoriesAndBranchesAreAllListed(t *testing.T) {
	f := &forge{pages: map[string][]string{
		"/orgs/acme/repos":          {`[{"full_name":"acme/a","default_branch":"main","private":true}]`, `[{"full_name":"acme/b"}]`},
		"/repos/search":             {`{"data":[{"full_name":"me/c"}]}`, `{"data":[{"full_name":"me/d"}]}`, `{"data":[]}`},
		"/repos/acme/shop/branches": {`[{"name":"main"}]`, `[{"name":"next"}]`},
	}}
	gi := f.serve(t, "gitea")
	repos, err := listGiteaRepos(gi.BaseURL, "tok", "acme")
	if err != nil || len(repos) != 2 || repos[0] != (GitRepo{FullName: "acme/a", DefaultBranch: "main", Private: true}) {
		t.Fatalf("%v %+v", err, repos)
	}
	if repos, err = listGiteaRepos(gi.BaseURL, "tok", ""); err != nil || len(repos) != 2 || repos[1].FullName != "me/d" {
		t.Fatalf("%v %+v", err, repos)
	}
	if names, err := listGiteaBranches(gi.BaseURL, "tok", "acme/shop"); err != nil || len(names) != 2 {
		t.Fatalf("%v %v", err, names)
	}
}

// A list of changed files is all of them or none: after a force push, or with
// a merge, what the provider names leaves some out.
func TestChangedFilesAreAllOrNone(t *testing.T) {
	file := `{"parents":[{}],"files":[{"filename":"web/a.ts"}]}`
	lab := "/projects/acme%2Fshop/repository/compare"
	tea, back := "/repos/acme/shop/compare/aa...bb", "/repos/acme/shop/compare/bb...aa"
	for name, c := range map[string]struct {
		provider string
		pages    map[string][]string
		want     string
	}{
		"gitlab, a moved file": {"gitlab", map[string][]string{lab: {`{"diffs":[{"new_path":"web/b","old_path":"api/b"}]}`}}, "web/b api/b"},
		"gitlab, cut short":    {"gitlab", map[string][]string{lab: {`{"compare_timeout":true,"diffs":[{"new_path":"web/b"}]}`}}, ""},
		"gitea":                {"gitea", map[string][]string{back: {`{"total_commits":0}`}, tea: {`{"total_commits":2,"commits":[` + file + "," + file + `]}`}}, "web/a.ts web/a.ts"},
		"gitea, force pushed":  {"gitea", map[string][]string{back: {`{"total_commits":1,"commits":[` + file + `]}`}, tea: {`{"total_commits":1,"commits":[` + file + `]}`}}, ""},
		"gitea, a merge":       {"gitea", map[string][]string{back: {`{}`}, tea: {`{"total_commits":1,"commits":[{"parents":[{},{}],"files":[{"filename":"web/a.ts"}]}]}`}}, ""},
		"gitea, cut short":     {"gitea", map[string][]string{back: {`{}`}, tea: {`{"total_commits":60,"commits":[` + file + `]}`}}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			f := &forge{pages: c.pages}
			got, err := (&GitIntegrationService{}).changedFiles(context.Background(), f.serve(t, c.provider), "acme/shop", "aa", "bb")
			if err != nil || strings.Join(got, " ") != c.want {
				t.Fatalf("%q, %v", got, err)
			}
		})
	}
}
