package service

import (
	"errors"
	"testing"

	"github.com/meshploy/packages/db"
	appk8s "github.com/meshploy/packages/server/k8s"
)

// A ready check decides when an app gets requests, and holds everything that
// could restart it back until it has answered once.
func TestReadyCheckProbes(t *testing.T) {
	ports := []db.ServicePort{{Port: 9000}, {Port: 8080, IsPrimary: true}}
	probesIn := func(svc db.Service) appk8s.WorkloadParams {
		svc.Ports = ports
		p := probesOf(&svc)
		return appk8s.WorkloadParams{LivenessProbe: p.live, ReadinessProbe: p.ready, StartupProbe: p.startup, StartSecs: p.startSecs}
	}

	if wp := probesIn(db.Service{}); wp.StartupProbe != nil || wp.ReadinessProbe != nil || wp.LivenessProbe != nil || wp.StartSecs != 0 {
		t.Fatalf("an app with no check got one: %+v", wp)
	}

	command := db.Service{HealthcheckCmd: `["true"]`}
	if wp := probesIn(command); wp.StartupProbe != nil || wp.ReadinessProbe.Exec == nil || wp.LivenessProbe.Exec == nil {
		t.Fatalf("a command check changed: %+v", wp)
	}

	wp := probesIn(db.Service{ReadyPath: "/ready", ReadyStartSecs: 121})
	if got := wp.StartupProbe.PeriodSeconds * wp.StartupProbe.FailureThreshold; got < 121 || got > 125 {
		t.Errorf("it may take %d seconds to start, want 121 rounded up to a check", got)
	}
	if wp.StartSecs != 121 || wp.ReadinessProbe.HTTPGet.Path != "/ready" || wp.ReadinessProbe.HTTPGet.Port.IntValue() != 8080 {
		t.Errorf("wrong ready check: %+v", wp.ReadinessProbe.HTTPGet)
	}
	if wp.LivenessProbe != nil {
		t.Error("an app is restarted without a path given for that")
	}
	if wp := probesIn(db.Service{ReadyPath: "/ready"}); wp.StartSecs != defaultStartSecs {
		t.Errorf("default start time %d", wp.StartSecs)
	}

	command.ReadyPath, command.ReadyPort = "/ready", 9000
	if wp := probesIn(command); wp.ReadinessProbe.HTTPGet == nil || wp.ReadinessProbe.HTTPGet.Port.IntValue() != 9000 || wp.LivenessProbe.Exec == nil {
		t.Errorf("beside a command check: %+v", wp)
	}
	command.LivePath = "/live"
	if wp := probesIn(command); wp.LivenessProbe.HTTPGet == nil || wp.LivenessProbe.HTTPGet.Path != "/live" {
		t.Errorf("the live path is not asked: %+v", wp.LivenessProbe)
	}
}

func TestReadyCheckIsChecked(t *testing.T) {
	str := func(s string) *string { return &s }
	num := func(n int) *int { return &n }
	app := db.Service{Type: db.ServiceTypeApplication}
	with := db.Service{Type: db.ServiceTypeApplication, ReadyPath: "/ready", ReadyPort: 9000, ReadyStartSecs: 300, LivePath: "/live"}

	for name, c := range map[string]struct {
		svc db.Service
		in  UpdateWorkloadInput
	}{
		"no slash":          {app, UpdateWorkloadInput{ReadyPath: str("ready")}},
		"a whole address":   {app, UpdateWorkloadInput{ReadyPath: str("http://169.254.169.254/")}},
		"a line break":      {app, UpdateWorkloadInput{ReadyPath: str("/a\nb")}},
		"port out of range": {app, UpdateWorkloadInput{ReadyPath: str("/ready"), ReadyPort: num(70000)}},
		"too long":          {app, UpdateWorkloadInput{ReadyPath: str("/ready"), ReadyStartSecs: num(3601)}},
		"live alone":        {app, UpdateWorkloadInput{LivePath: str("/live")}},
		"a database":        {db.Service{Type: db.ServiceTypeDatabase}, UpdateWorkloadInput{ReadyPath: str("/ready")}},
	} {
		if _, err := readyCheckUpdates(c.svc, c.in); !errors.Is(err, ErrBadReadyCheck) {
			t.Errorf("%s: %v", name, err)
		}
	}

	if got, err := readyCheckUpdates(with, UpdateWorkloadInput{}); got != nil || err != nil {
		t.Errorf("a change of something else touches it: %v %v", got, err)
	}
	got, err := readyCheckUpdates(with, UpdateWorkloadInput{ReadyPath: str(" /up ")})
	if err != nil || got["ready_path"] != "/up" || got["ready_port"] != 9000 || got["live_path"] != "/live" {
		t.Errorf("changing the path alone: %v %v", got, err)
	}
	got, err = readyCheckUpdates(with, UpdateWorkloadInput{ReadyPath: str("")})
	if err != nil || got["ready_path"] != "" || got["ready_port"] != 0 || got["ready_start_secs"] != 0 || got["live_path"] != "" {
		t.Errorf("turning it off leaves some behind: %v %v", got, err)
	}
}

func TestRequestLimitIsChecked(t *testing.T) {
	num := func(n int) *int { return &n }
	app := db.Service{Type: db.ServiceTypeApplication}
	for name, c := range map[string]struct {
		svc db.Service
		in  UpdateWorkloadInput
	}{
		"below zero":    {app, UpdateWorkloadInput{MaxConcurrent: num(-1)}},
		"too many":      {app, UpdateWorkloadInput{MaxConcurrent: num(10001)}},
		"a long line":   {app, UpdateWorkloadInput{MaxConcurrent: num(1), MaxWaiting: num(10001)}},
		"a long wait":   {app, UpdateWorkloadInput{MaxConcurrent: num(1), MaxWaiting: num(1), MaxWaitSecs: num(301)}},
		"not on an app": {db.Service{Type: db.ServiceTypeDatabase}, UpdateWorkloadInput{MaxConcurrent: num(1)}},
	} {
		if _, err := requestLimitUpdates(c.svc, c.in); !errors.Is(err, ErrBadRequestLimit) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if got, err := requestLimitUpdates(app, UpdateWorkloadInput{}); got != nil || err != nil {
		t.Errorf("a change of something else touches it: %v %v", got, err)
	}
	limited := db.Service{Type: db.ServiceTypeApplication, MaxConcurrent: 2, MaxWaiting: 8, MaxWaitSecs: 10}
	got, err := requestLimitUpdates(limited, UpdateWorkloadInput{MaxConcurrent: num(4)})
	if err != nil || got["max_concurrent"] != 4 || got["max_waiting"] != 8 || got["max_wait_secs"] != 10 {
		t.Errorf("changing one alone: %v %v", got, err)
	}
	got, err = requestLimitUpdates(limited, UpdateWorkloadInput{MaxConcurrent: num(0)})
	if err != nil || got["max_waiting"] != 0 || got["max_wait_secs"] != 0 {
		t.Errorf("turning it off leaves some behind: %v %v", got, err)
	}
}
