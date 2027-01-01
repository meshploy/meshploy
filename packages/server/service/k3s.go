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
	meshdb "github.com/meshploy/packages/db"
	"github.com/meshploy/packages/hostagent"
)

// The cluster's k3s is upgraded by its server's own CLI (`meshploy k3s
// upgrade`): the API asks for it through the host agent, shows how it goes,
// and holds back changes to the cluster meanwhile.

// k3sOwnerSees stands for an upgrade's error wherever others than the owner
// read it: it can name machines and what runs on them.
const k3sOwnerSees = "The owner of this server can see why."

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
		st.Report = &hostagent.K3sReport{CheckedAt: r.CheckedAt, Current: r.Current, Next: r.Next, NeedsMeshploy: r.NeedsMeshploy, TooOldFor: r.TooOldFor}
		if r.Error != "" {
			st.Report.Error = k3sOwnerSees
		}
	}
	if r := st.Run; r != nil {
		st.Run = &hostagent.K3sRun{ID: r.ID, State: r.State, From: r.From, To: r.To,
			StartedAt: r.StartedAt, HeartbeatAt: r.HeartbeatAt, FinishedAt: r.FinishedAt, RolledBack: r.RolledBack, Stranded: r.Stranded}
		if r.Error != "" {
			st.Run.Error = k3sOwnerSees
		}
		if r.CatchUp != nil {
			st.Run.CatchUp = &hostagent.K3sCatchUp{}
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
	// k3sBackupBeat is how often a backup under way is told again.
	k3sBackupBeat = hostagent.BackupBeat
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

// Held is whether changes wait: an upgrade is running, or left the server
// where going back loses them. Another that went silent holds nothing, so a
// dead run never locks the console.
func (h *K3sHold) Held() bool { return h.Why() != "" }

// Why is what to tell someone whose change is refused, empty when none is.
func (h *K3sHold) Why() string {
	run := h.lastRun()
	switch {
	case run.Live(time.Now()):
		return "k3s is being upgraded: apps keep running, and changes are possible again in a few minutes"
	case run != nil && run.Stranded:
		return "an upgrade of k3s failed and the gateway did not go back: it will lose what changes until then, so changes are refused. The server's owner finishes going back on the gateway, with sudo meshploy k3s rollback"
	}
	return ""
}

// Upgrading is whether an upgrade is running, for what changes nothing that
// going back would lose.
func (h *K3sHold) Upgrading() bool { return h.lastRun().Live(time.Now()) }

func (h *K3sHold) lastRun() *hostagent.K3sRun {
	if h == nil || h.host == nil {
		return nil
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
	return h.run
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
	t := time.NewTicker(k3sBackupBeat)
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

// Wait returns once changes are possible.
func (h *K3sHold) Wait(ctx context.Context) {
	for h.Held() {
		select {
		case <-ctx.Done():
			return
		case <-time.After(k3sHoldEvery):
		}
	}
}

// followK3s tells the server's own organization how each upgrade ended, and
// when a patch did not start at night.
func (s *SystemService) followK3s(ctx context.Context, every time.Duration) {
	if s.host() == nil {
		return
	}
	t := time.NewTicker(every)
	defer t.Stop()
	var ended *hostagent.K3sRun // the last one that is over and told
	blocked := ""
	for first := true; ; {
		if report, run, err := hostagent.ReadK3s(s.host()); err == nil {
			if first {
				ended = s.toldK3s(ctx, run)
			}
			if k3sOver(ended, run) {
				s.tellK3s(ctx, run)
				ended = run
			}
			nowBlocked := ""
			if report != nil {
				nowBlocked = report.NightBlocked
			}
			if !first && blocked == "" && nowBlocked != "" {
				s.tellK3sEvent(ctx, "cluster.upgrade_failed", NotificationData{
					Detail: "The patch after " + report.Current + " did not start that night. The server tries again each night", Error: k3sOwnerSees})
			}
			blocked, first = nowBlocked, false
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// toldK3s is what the API that ran before this one told of run: all of it,
// unless it ended lately and nothing was sent since it started, as when the
// server lost its power during the upgrade.
func (s *SystemService) toldK3s(ctx context.Context, run *hostagent.K3sRun) *hostagent.K3sRun {
	if run == nil {
		return nil
	}
	if run.State == hostagent.RequestRunning {
		if run.CatchUp == nil {
			return nil
		}
		// The upgrade it follows was told.
		before := *run
		before.State = run.CatchUp.State
		return &before
	}
	started, err := time.Parse(time.RFC3339, run.StartedAt)
	finished, errEnd := time.Parse(time.RFC3339, run.FinishedAt)
	if err != nil || errEnd != nil || time.Since(finished) > time.Hour {
		return run
	}
	var sent int64
	if err := s.db.WithContext(ctx).Model(&meshdb.NotificationDelivery{}).
		Where("event IN ? AND created_at >= ?", []string{"cluster.upgraded", "cluster.upgrade_failed"}, started).
		Count(&sent).Error; err != nil || sent > 0 {
		return run
	}
	return nil
}

func (s *SystemService) tellK3s(ctx context.Context, run *hostagent.K3sRun) {
	data := NotificationData{Detail: run.From + " → " + run.To}
	if run.Error == "" {
		if n := len(run.Reboot); n > 0 {
			data.Detail += fmt.Sprintf(". Machines to restart to finish: %d, named in Settings", n)
		}
		s.tellK3sEvent(ctx, "cluster.upgraded", data)
		return
	}
	data.Error = k3sOwnerSees
	if run.RolledBack {
		data.Detail += ". The cluster is back on " + run.From
	}
	s.tellK3sEvent(ctx, "cluster.upgrade_failed", data)
}

func (s *SystemService) tellK3sEvent(ctx context.Context, event string, data NotificationData) {
	org, err := firstOrganization(ctx, s.db)
	if err != nil {
		return
	}
	data.Link = "/settings"
	s.notif.Dispatch(ctx, org.ID, event, data)
}

// k3sOver is whether run ended, or failed on one more machine, since last.
func k3sOver(last, run *hostagent.K3sRun) bool {
	return run != nil && run.State != hostagent.RequestRunning &&
		(last == nil || last.ID != run.ID || last.State != run.State || last.Error != run.Error)
}
