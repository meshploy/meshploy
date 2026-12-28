package cmd

import (
	"strings"
	"testing"
	"time"

	"github.com/meshploy/packages/client"
	"github.com/spf13/cobra"
)

var previewLevels = []client.EnvironmentLevel{
	{ProjectID: "p", Name: "production", Namespace: "shop"},
	{ProjectID: "s", Name: "staging", Namespace: "shop-staging"},
	{ProjectID: "d", Name: "dev", Namespace: "shop-dev"},
}

func settingsFrom(t *testing.T, now *client.PreviewSettings, args ...string) (client.SetPreviewSettingsBody, error) {
	t.Helper()
	c := &cobra.Command{}
	previewOnFlags(c)
	if err := c.ParseFlags(args); err != nil {
		t.Fatal(err)
	}
	return previewSettings(c, now, previewLevels)
}

// One flag changes one setting: a limit raised must not turn comments back on,
// nor take production's databases away and every preview with them.
func TestPreviewOnKeepsWhatIsNotNamed(t *testing.T) {
	if got, err := settingsFrom(t, nil); err != nil || got != (client.SetPreviewSettingsBody{BaseLevelID: "d"}) {
		t.Errorf("first time: %+v, %v", got, err)
	}
	now := &client.PreviewSettings{BaseLevelID: "s", MaxActive: 3, IdleDays: 14, UseProductionDatabase: true, CommentsOff: true}
	want := client.SetPreviewSettingsBody{BaseLevelID: "s", MaxActive: 8, IdleDays: 14, UseProductionDatabase: true, CommentsOff: true}
	if got, err := settingsFrom(t, now, "--max", "8"); err != nil || got != want {
		t.Errorf("--max: %+v, %v", got, err)
	}
	want = client.SetPreviewSettingsBody{BaseLevelID: "p", MaxActive: 3, IdleDays: 14}
	if got, err := settingsFrom(t, now, "--level", "production", "--comments", "--production-databases=false"); err != nil || got != want {
		t.Errorf("the rest: %+v, %v", got, err)
	}
	for _, args := range [][]string{{"--level", "qa"}, {"--max", "0"}, {"--max", "21"}, {"--idle-days", "31"}} {
		if _, err := settingsFrom(t, now, args...); err == nil {
			t.Errorf("%v was taken", args)
		}
	}
}

func TestPreviewListSaysWhereEachStands(t *testing.T) {
	service := func(status string) client.Preview {
		v := client.Preview{Repo: "acme/shop", Number: 12, Status: "live", LevelID: "x", LevelName: "pr-12", Hostnames: []string{"app-pr-12.example.com"}}
		v.Services = append(v.Services, struct {
			Name   string `json:"name"`
			Status string `json:"status"`
		}{"web", status})
		return v
	}
	checked := time.Now()
	print := func(set client.PreviewSettings, previews ...client.Preview) string {
		var out strings.Builder
		if err := writePreviews(&out, &client.Project{Slug: "shop"}, &client.ProjectPreviews{Settings: &set, ProductionServices: []string{"mailer"}}, previews); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	for status, want := range map[string]string{"running": "live", "deploying": "deploying", "error": "web failed"} {
		got := print(client.PreviewSettings{CheckedAt: &checked}, service(status))
		for _, w := range []string{"acme/shop#12", " " + want + " ", "shop-pr-12", "https://app-pr-12.example.com"} {
			if !strings.Contains(got, w) {
				t.Errorf("%s: no %q in\n%s", status, w, got)
			}
		}
	}
	got := print(client.PreviewSettings{CheckedAt: &checked, LastError: "401", CommentsRefused: "acme-app"},
		client.Preview{Repo: "acme/shop", Number: 13, Title: "a\x1b[2J\nb", Status: "failed", Error: "no room"})
	for _, w := range []string{"acme/shop#13: no room", "failed: 401", "acme-app is not allowed to comment", "in production, which use its real data: mailer", "a [2J b"} {
		if !strings.Contains(got, w) {
			t.Errorf("no %q in\n%s", w, got)
		}
	}
	if got := print(client.PreviewSettings{}); !strings.Contains(got, "not been checked yet") {
		t.Error(got)
	}
}

func TestAPullRequestIsNamedByItsNumber(t *testing.T) {
	previews := []client.Preview{{ID: "1", Repo: "acme/shop", Number: 12}, {ID: "2", Repo: "acme/api", Number: 12}, {ID: "3", Repo: "acme/api", Number: 4}}
	for _, c := range []struct{ ref, repo, want string }{{"#4", "", "3"}, {"12", "Acme/API", "2"}, {"12", "", ""}, {"5", "", ""}, {"pr", "", ""}} {
		got, err := findPreview(previews, c.ref, c.repo)
		if (err != nil) != (c.want == "") || (got != nil && got.ID != c.want) {
			t.Errorf("%s %s: %+v, %v", c.ref, c.repo, got, err)
		}
	}
}
