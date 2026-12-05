package scaleset

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// fakeGitHub answers as GitHub's API and Actions service do, on one server.
type fakeGitHub struct {
	t           *testing.T
	srv         *httptest.Server
	handshakes  atomic.Int32
	rejectFirst atomic.Int32 // registration handshakes to refuse with 401
	polls       atomic.Int32
	acked       []int
	acquired    []int64
	sessionBusy bool
	queueToken  string
}

func adminJWT(t *testing.T, exp time.Time) string {
	t.Helper()
	s, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.RegisteredClaims{ExpiresAt: jwt.NewNumericDate(exp)}).SignedString([]byte("k"))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func newFake(t *testing.T) (*fakeGitHub, *Client) {
	f := &fakeGitHub{t: t, queueToken: "q1"}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /orgs/acme/actions/runners/registration-token", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer inst-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(map[string]string{"token": "reg-token"})
	})
	mux.HandleFunc("POST /actions/runner-registration", func(w http.ResponseWriter, r *http.Request) {
		f.handshakes.Add(1)
		if f.rejectFirst.Load() > 0 {
			f.rejectFirst.Add(-1)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var body map[string]string
		json.NewDecoder(r.Body).Decode(&body)
		if r.Header.Get("Authorization") != "RemoteAuth reg-token" || body["url"] != "https://github.com/acme" || body["runner_event"] != "register" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"url": f.srv.URL + "/svc/", "token": adminJWT(t, time.Now().Add(time.Hour))})
	})
	svc := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") || r.URL.Query().Get("api-version") != apiVersion {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			h(w, r)
		}
	}
	mux.HandleFunc("GET /svc/_apis/runtime/runnergroups/", svc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("\xef\xbb\xbf" + `{"count":1,"value":[{"id":1,"name":"Default","isDefaultGroup":true}]}`))
	}))
	mux.HandleFunc("GET /svc/_apis/runtime/runnerscalesets", svc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("name") == "ci" {
			w.Write([]byte(`{"count":1,"value":[{"id":7,"name":"ci","runnerGroupId":1}]}`))
			return
		}
		w.Write([]byte(`{"count":0,"value":[]}`))
	}))
	mux.HandleFunc("POST /svc/_apis/runtime/runnerscalesets", svc(func(w http.ResponseWriter, r *http.Request) {
		var s ScaleSet
		json.NewDecoder(r.Body).Decode(&s)
		if len(s.Labels) != 1 || s.Labels[0].Name != s.Name || s.Labels[0].Type != "System" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		s.ID = 9
		json.NewEncoder(w).Encode(s)
	}))
	mux.HandleFunc("POST /svc/_apis/runtime/runnerscalesets/7/generatejitconfig", svc(func(w http.ResponseWriter, r *http.Request) {
		var in map[string]string
		json.NewDecoder(r.Body).Decode(&in)
		json.NewEncoder(w).Encode(map[string]any{"runner": map[string]any{"id": 42, "name": in["name"]}, "encodedJITConfig": "ZW5jb2RlZA=="})
	}))
	mux.HandleFunc("POST /svc/_apis/runtime/runnerscalesets/7/sessions", svc(func(w http.ResponseWriter, r *http.Request) {
		if f.sessionBusy {
			w.WriteHeader(http.StatusConflict)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{
			"sessionId": "6ba7b810-9dad-11d1-80b4-00c04fd430c8", "messageQueueUrl": f.srv.URL + "/queue",
			"messageQueueAccessToken": f.queueToken, "statistics": map[string]int{"totalAssignedJobs": 2},
		})
	}))
	mux.HandleFunc("PATCH /svc/_apis/runtime/runnerscalesets/7/sessions/6ba7b810-9dad-11d1-80b4-00c04fd430c8", svc(func(w http.ResponseWriter, r *http.Request) {
		f.queueToken = "q2"
		json.NewEncoder(w).Encode(map[string]any{
			"sessionId": "6ba7b810-9dad-11d1-80b4-00c04fd430c8", "messageQueueUrl": f.srv.URL + "/queue", "messageQueueAccessToken": "q2",
		})
	}))
	mux.HandleFunc("GET /queue", func(w http.ResponseWriter, r *http.Request) {
		f.polls.Add(1)
		if r.Header.Get("Authorization") != "Bearer "+f.queueToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Header.Get(maxCapacityHeader) != "4" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if r.URL.Query().Get("lastMessageId") == "11" {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		body, _ := json.Marshal([]map[string]any{
			{"messageType": "JobAssigned", "runnerRequestId": 100, "repositoryName": "api", "ownerName": "acme", "jobDisplayName": "test"},
			{"messageType": "JobCompleted", "runnerRequestId": 99, "result": "succeeded", "runnerName": "ci-abc", "runnerId": 41},
			{"messageType": "SomethingNew"},
		})
		json.NewEncoder(w).Encode(map[string]any{
			"messageId": 11, "messageType": "RunnerScaleSetJobMessages", "body": string(body),
			"statistics": map[string]int{"totalAssignedJobs": 3},
		})
	})
	mux.HandleFunc("POST /svc/_apis/runtime/runnerscalesets/7/acquirejobs", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+f.queueToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var ids []int64
		if err := json.NewDecoder(r.Body).Decode(&ids); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		f.acquired = append(f.acquired, ids...)
		json.NewEncoder(w).Encode(map[string]any{"count": len(ids), "value": ids})
	})
	mux.HandleFunc("DELETE /queue/11", func(w http.ResponseWriter, r *http.Request) {
		f.acked = append(f.acked, 11)
		w.WriteHeader(http.StatusNoContent)
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	c := New(Scope{Owner: "acme"}, func(context.Context) (string, error) { return "inst-token", nil }, f.srv.Client())
	c.apiBase = f.srv.URL
	return f, c
}

func TestTheHandshakeIsDoneOnceAndRetriedWhenTheNewTokenIsNotYetAccepted(t *testing.T) {
	f, c := newFake(t)
	f.rejectFirst.Store(1)
	ctx := context.Background()
	if id, err := c.DefaultRunnerGroup(ctx); err != nil || id != 1 {
		t.Fatalf("default group = %d, %v", id, err)
	}
	if _, err := c.ScaleSet(ctx, 1, "ci"); err != nil {
		t.Fatal(err)
	}
	if n := f.handshakes.Load(); n != 2 {
		t.Fatalf("handshakes = %d, want 2: one refused, then one kept for both calls", n)
	}
}

func TestScaleSetsAreFoundOrCreatedWithTheirNameAsLabel(t *testing.T) {
	_, c := newFake(t)
	ctx := context.Background()
	got, err := c.ScaleSet(ctx, 1, "ci")
	if err != nil || got == nil || got.ID != 7 {
		t.Fatalf("existing = %+v, %v", got, err)
	}
	none, err := c.ScaleSet(ctx, 1, "other")
	if err != nil || none != nil {
		t.Fatalf("missing = %+v, %v", none, err)
	}
	made, err := c.CreateScaleSet(ctx, ScaleSet{Name: "build", RunnerGroupID: 1})
	if err != nil || made.ID != 9 {
		t.Fatalf("created = %+v, %v", made, err)
	}
}

func TestAJITConfigNamesItsRunner(t *testing.T) {
	_, c := newFake(t)
	cfg, err := c.JITConfig(context.Background(), 7, "ci-abc", "_work")
	if err != nil || cfg.Encoded == "" || cfg.Runner == nil || cfg.Runner.ID != 42 || cfg.Runner.Name != "ci-abc" {
		t.Fatalf("config = %+v, %v", cfg, err)
	}
}

func TestASessionPollsRenewsItsTokenAndAcknowledges(t *testing.T) {
	f, c := newFake(t)
	ctx := context.Background()
	s, err := c.OpenSession(ctx, 7, "meshploy")
	if err != nil {
		t.Fatal(err)
	}
	if st := s.Statistics(); st == nil || st.TotalAssignedJobs != 2 {
		t.Fatalf("opening statistics = %+v", st)
	}
	f.queueToken = "q2" // the session's token has expired; a refresh gives q2
	msg, err := s.Next(ctx, 0, 4)
	if err != nil {
		t.Fatal(err)
	}
	if msg.ID != 11 || msg.Statistics.TotalAssignedJobs != 3 || len(msg.Jobs) != 2 {
		t.Fatalf("message = %+v", msg)
	}
	if j := msg.Jobs[0]; j.Kind != JobAssigned || j.RunnerRequestID != 100 || j.Repo != "api" || j.JobName != "test" {
		t.Fatalf("assigned = %+v", j)
	}
	if j := msg.Jobs[1]; j.Kind != JobCompleted || j.Result != "succeeded" || j.RunnerName != "ci-abc" || j.RunnerID != 41 {
		t.Fatalf("completed = %+v", j)
	}
	f.queueToken = "q3" // expired again: acquiring refreshes too
	got, err := s.AcquireJobs(ctx, []int64{100, 101})
	if err != nil || len(got) != 2 || len(f.acquired) != 2 || f.acquired[0] != 100 {
		t.Fatalf("acquire: %v, got %v, server saw %v", err, got, f.acquired)
	}
	if err := s.Ack(ctx, msg.ID); err != nil || len(f.acked) != 1 {
		t.Fatalf("ack: %v, acked %v", err, f.acked)
	}
	empty, err := s.Next(ctx, msg.ID, 4)
	if err != nil || empty != nil {
		t.Fatalf("an empty poll = %+v, %v", empty, err)
	}
}

func TestASecondListenerIsToldTheSessionIsHeld(t *testing.T) {
	f, c := newFake(t)
	f.sessionBusy = true
	if _, err := c.OpenSession(context.Background(), 7, "meshploy"); !errors.Is(err, ErrSessionConflict) {
		t.Fatalf("err = %v, want ErrSessionConflict", err)
	}
}

func TestARepositoryScopeRegistersAtTheRepository(t *testing.T) {
	s := Scope{Owner: "acme", Repo: "api"}
	if s.registrationTokenPath() != "/repos/acme/api/actions/runners/registration-token" || s.configURL() != "https://github.com/acme/api" {
		t.Fatalf("repo scope: %s %s", s.registrationTokenPath(), s.configURL())
	}
}
