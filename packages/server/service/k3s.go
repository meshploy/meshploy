package service

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/meshploy/packages/hostagent"
)

// The cluster's k3s is upgraded by its server's own CLI (`meshploy k3s
// upgrade`): the API asks for it through the host agent, shows how it goes,
// and holds back changes to the cluster meanwhile.

var (
	ErrK3sUpgradeRunning = errors.New("a k3s upgrade is already queued or running")
	ErrK3sSettings       = errors.New("the hour must be from 0 to 23")
)

// K3sStatus is where the cluster's k3s stands, for the console.
type K3sStatus struct {
	// Owner is whether the current user owns this server, the only one who
	// upgrades it. Enabled is whether its host agent reports.
	Owner   bool `json:"owner"`
	Enabled bool `json:"enabled"`
	// Pending is an upgrade the host agent has not taken yet.
	Pending bool `json:"pending"`
	// Request is the request asked about, once taken: what refused it is there.
	Request *hostagent.RequestStatus `json:"request,omitempty"`
	Report  *hostagent.K3sReport     `json:"report,omitempty"`
	// Run is the last upgrade. Live is whether it is running now.
	Run  *hostagent.K3sRun `json:"run,omitempty"`
	Live bool              `json:"live"`
}

// GetK3s reports the cluster's k3s, and the request with that id when one is
// named. Any member may read it: changes are held back for everyone while it
// is upgraded. The steps are the owner's.
func (s *SystemService) GetK3s(ctx context.Context, userID uuid.UUID, requestID string) (K3sStatus, error) {
	var out K3sStatus
	owner, err := s.IsInstanceOwner(ctx, userID)
	if err != nil {
		return out, err
	}
	out.Owner = owner
	host := s.host()
	if host == nil {
		return out, nil
	}
	out.Enabled = s.HostAgentStatus().Reporting
	if out.Report, out.Run, err = hostagent.ReadK3s(host); err != nil {
		return out, err
	}
	out.Live = out.Run.Live(time.Now())
	if !owner {
		return out.forMembers(), nil
	}
	pending, err := hostagent.PendingRequests(host)
	if err != nil {
		return out, err
	}
	for _, req := range pending {
		out.Pending = out.Pending || req.Type == hostagent.RequestClusterUpgrade
	}
	if requestID != "" {
		out.Request, err = hostagent.ReadRequestStatus(host, requestID)
	}
	return out, err
}

// forMembers keeps what anyone may know: the releases and how the upgrade
// goes, not the machines' names nor what failed.
func (st K3sStatus) forMembers() K3sStatus {
	if r := st.Report; r != nil {
		st.Report = &hostagent.K3sReport{CheckedAt: r.CheckedAt, Current: r.Current, Next: r.Next, Patch: r.Patch}
	}
	if r := st.Run; r != nil {
		st.Run = &hostagent.K3sRun{ID: r.ID, State: r.State, From: r.From, To: r.To,
			StartedAt: r.StartedAt, HeartbeatAt: r.HeartbeatAt, FinishedAt: r.FinishedAt, RolledBack: r.RolledBack}
	}
	return st
}

// RequestK3sUpgrade asks for the next validated release. The server's owner
// only, as for an upgrade of Meshploy.
func (s *SystemService) RequestK3sUpgrade(ctx context.Context, userID uuid.UUID) (string, error) {
	st, err := s.GetK3s(ctx, userID, "")
	if err != nil {
		return "", err
	}
	if st.Owner && (st.Pending || st.Live) {
		return "", ErrK3sUpgradeRunning
	}
	return s.queueForK3s(st, userID, hostagent.RequestClusterUpgrade, nil)
}

// SetK3sSettings says whether the server takes patches by itself, and when.
func (s *SystemService) SetK3sSettings(ctx context.Context, userID uuid.UUID, settings hostagent.K3sSettings) (string, error) {
	st, err := s.GetK3s(ctx, userID, "")
	if err != nil {
		return "", err
	}
	if _, ok := hostagent.ParseK3sSettings(settings.Args()); !ok {
		return "", ErrK3sSettings
	}
	return s.queueForK3s(st, userID, hostagent.RequestClusterSettings, settings.Args())
}

func (s *SystemService) queueForK3s(st K3sStatus, userID uuid.UUID, kind string, args map[string]string) (string, error) {
	if !st.Owner {
		return "", ErrNotInstanceOwner
	}
	if !st.Enabled {
		return "", ErrHostAgentNotReporting
	}
	req := hostagent.Request{ID: uuid.NewString(), Type: kind, RequestedBy: userID.String(), RequestedAt: time.Now().UTC(), Args: args}
	if err := hostagent.QueueRequest(s.host(), req); err != nil {
		return "", fmt.Errorf("ask the host agent: %w", err)
	}
	log.Printf("k3s: user %s queued %s (request %s)", userID, kind, req.ID)
	return req.ID, nil
}

// k3sHoldEvery is how often the hold looks at the upgrade again.
var k3sHoldEvery = 2 * time.Second

// K3sHold holds changes to the cluster while its k3s is upgraded: going back
// may restore the cluster's database, and lose them. Nil holds nothing.
type K3sHold struct {
	host hostagent.Folder

	mu     sync.Mutex
	readAt time.Time
	run    *hostagent.K3sRun
}

// Held is whether an upgrade is running. One that went silent holds nothing,
// so a dead run never locks the console.
func (h *K3sHold) Held() bool {
	if h == nil || h.host == nil {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	now := time.Now()
	if now.Sub(h.readAt) >= k3sHoldEvery {
		h.readAt = now
		// Unreadable for a moment, the last answer stands until it is stale.
		if _, run, err := hostagent.ReadK3s(h.host); err == nil {
			h.run = run
		}
	}
	return h.run.Live(now)
}

// Wait returns once no upgrade is running.
func (h *K3sHold) Wait(ctx context.Context) {
	for h.Held() {
		select {
		case <-ctx.Done():
			return
		case <-time.After(k3sHoldEvery):
		}
	}
}

// followK3s tells the server's own organization how each upgrade ended.
func (s *SystemService) followK3s(ctx context.Context) {
	if s.host() == nil {
		return
	}
	_, last, _ := hostagent.ReadK3s(s.host())
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		_, run, err := hostagent.ReadK3s(s.host())
		if err != nil || run == nil {
			continue
		}
		over := k3sOver(last, run)
		last = run
		if !over {
			continue
		}
		org, err := firstOrganization(ctx, s.db)
		if err != nil {
			continue
		}
		data := NotificationData{Detail: run.From + " → " + run.To, Link: "/settings", Error: run.Error}
		if run.Error == "" {
			s.notif.Dispatch(ctx, org.ID, "cluster.upgraded", data)
			continue
		}
		if run.RolledBack {
			data.Detail += ". The cluster is back on " + run.From
		}
		s.notif.Dispatch(ctx, org.ID, "cluster.upgrade_failed", data)
	}
}

// k3sOver is whether run ended, or failed on one more machine, since last.
func k3sOver(last, run *hostagent.K3sRun) bool {
	return run.State != hostagent.RequestRunning &&
		(last == nil || last.ID != run.ID || last.State != run.State || last.Error != run.Error)
}
