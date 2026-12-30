package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/meshploy/packages/hostagent"
)

// The cluster's k3s is upgraded by its server's own CLI (`meshploy k3s
// upgrade`): the API asks for it through the host agent, shows how it goes,
// and holds back changes to the cluster meanwhile.

var ErrK3sUpgradeRunning = errors.New("a k3s upgrade is already queued or running")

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
		st.Report = &hostagent.K3sReport{CheckedAt: r.CheckedAt, Current: r.Current, Next: r.Next, NeedsMeshploy: r.NeedsMeshploy}
	}
	if r := st.Run; r != nil {
		st.Run = &hostagent.K3sRun{ID: r.ID, State: r.State, From: r.From, To: r.To,
			StartedAt: r.StartedAt, HeartbeatAt: r.HeartbeatAt, FinishedAt: r.FinishedAt, RolledBack: r.RolledBack}
		if r.Error != "" {
			st.Run.Error = "The owner of this server can see why."
		}
	}
	return st
}

// RequestK3sUpgrade asks for release, the next validated one as it was shown.
// The server's owner only, as for an upgrade of Meshploy.
func (s *SystemService) RequestK3sUpgrade(ctx context.Context, userID uuid.UUID, release string) (string, error) {
	st, err := s.GetK3s(ctx, userID, "")
	if err != nil {
		return "", err
	}
	if st.Owner && (st.Pending || st.Live) {
		return "", ErrK3sUpgradeRunning
	}
	return s.queueForK3s(st, userID, hostagent.RequestClusterUpgrade, map[string]string{"release": release})
}

// SetK3sSettings says whether the server takes patches by itself, and when.
func (s *SystemService) SetK3sSettings(ctx context.Context, userID uuid.UUID, settings hostagent.K3sSettings) (string, error) {
	st, err := s.GetK3s(ctx, userID, "")
	if err != nil {
		return "", err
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

var (
	// k3sHoldEvery is how often the hold looks at the upgrade again.
	k3sHoldEvery = 2 * time.Second
	// k3sHoldPatience is how long a caller waits for that look. Through a
	// cluster agent that is gone it takes far longer, and the last answer
	// stands meanwhile.
	k3sHoldPatience = time.Second
)

// K3sHold holds changes to the cluster while its k3s is upgraded: going back
// may restore the cluster's database, and lose them. The other way round, it
// tells the host agent of what an upgrade would cut and cannot see in the
// cluster. Nil holds nothing.
type K3sHold struct {
	host hostagent.Folder

	mu      sync.Mutex
	readAt  time.Time
	reading chan struct{} // closed once the look under way is over
	run     *hostagent.K3sRun

	backupMu sync.Mutex
	backups  int
	beat     chan struct{} // closed when the last backup ends
	untold   bool          // the host agent could not be told, which was logged
}

// Held is whether an upgrade is running. One that went silent holds nothing,
// so a dead run never locks the console.
func (h *K3sHold) Held() bool {
	if h == nil || h.host == nil {
		return false
	}
	h.mu.Lock()
	if h.reading == nil && time.Since(h.readAt) >= k3sHoldEvery {
		h.reading = make(chan struct{})
		go h.look(h.reading)
	}
	reading := h.reading
	h.mu.Unlock()
	if reading != nil {
		select {
		case <-reading:
		case <-time.After(k3sHoldPatience):
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.run.Live(time.Now())
}

func (h *K3sHold) look(done chan struct{}) {
	run, err := hostagent.ReadK3sRun(h.host)
	h.mu.Lock()
	defer h.mu.Unlock()
	// Unreadable for a moment, the last answer stands until it is stale.
	if err == nil {
		h.run = run
	}
	h.readAt, h.reading = time.Now(), nil
	close(done)
}

// BackingUp keeps an upgrade from starting until done is called: a backup or a
// restore under way in a database is cut by one, and shows nowhere in the
// cluster.
func (h *K3sHold) BackingUp() (done func()) {
	if h == nil || h.host == nil {
		return func() {}
	}
	h.backupMu.Lock()
	defer h.backupMu.Unlock()
	if h.backups++; h.backups == 1 {
		h.tell(true)
		h.beat = make(chan struct{})
		go h.keepTelling(h.beat)
	}
	return func() {
		h.backupMu.Lock()
		defer h.backupMu.Unlock()
		if h.backups--; h.backups == 0 {
			close(h.beat)
			h.beat = nil
			h.tell(false)
		}
	}
}

func (h *K3sHold) keepTelling(beat chan struct{}) {
	t := time.NewTicker(hostagent.BackupBeat)
	defer t.Stop()
	for {
		select {
		case <-beat:
			return
		case <-t.C:
		}
		h.backupMu.Lock()
		if h.beat == beat {
			h.tell(true)
		}
		h.backupMu.Unlock()
	}
}

func (h *K3sHold) tell(running bool) {
	b, err := json.Marshal(hostagent.Backup{Running: running})
	if err == nil {
		err = h.host.Put(hostagent.BackupFile, b, false)
	}
	if errors.Is(err, fs.ErrNotExist) {
		return // no host agent on this machine, so no upgrade either
	}
	if err != nil && !h.untold {
		log.Printf("k3s: the host agent is not told of backups, and may upgrade during one: %v", err)
	}
	h.untold = err != nil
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
func (s *SystemService) followK3s(ctx context.Context, every time.Duration) {
	if s.host() == nil {
		return
	}
	t := time.NewTicker(every)
	defer t.Stop()
	var last *hostagent.K3sRun
	// What the first look finds was told before the API started.
	for known := false; ; {
		if run, err := hostagent.ReadK3sRun(s.host()); err == nil {
			if known && k3sOver(last, run) {
				s.tellK3s(ctx, run)
			}
			last, known = run, true
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *SystemService) tellK3s(ctx context.Context, run *hostagent.K3sRun) {
	org, err := firstOrganization(ctx, s.db)
	if err != nil {
		return
	}
	data := NotificationData{Detail: run.From + " → " + run.To, Link: "/settings", Error: run.Error}
	if run.Error == "" {
		s.notif.Dispatch(ctx, org.ID, "cluster.upgraded", data)
		return
	}
	if run.RolledBack {
		data.Detail += ". The cluster is back on " + run.From
	}
	s.notif.Dispatch(ctx, org.ID, "cluster.upgrade_failed", data)
}

// k3sOver is whether run ended, or failed on one more machine, since last.
func k3sOver(last, run *hostagent.K3sRun) bool {
	return run != nil && run.State != hostagent.RequestRunning &&
		(last == nil || last.ID != run.ID || last.State != run.State || last.Error != run.Error)
}
