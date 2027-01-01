package hostagent

import (
	"encoding/json"
	"strconv"
	"time"
)

const (
	// K3sRunFile is the last k3s upgrade, under state/.
	K3sRunFile = "k3s-run.json"
	// K3sFile is where the cluster's k3s stands, under state/.
	K3sFile = "k3s.json"
	// K3sSettingsFile and K3sUpgradeFile are the results of cluster.settings
	// and cluster.upgrade. The first is also where the settings are kept.
	K3sSettingsFile = "k3s-settings.json"
	K3sUpgradeFile  = "k3s-upgrade.json"
	// K3sRunStaleAfter is how long a running upgrade may stay silent, it beats
	// every 10 seconds, before a reader takes it for interrupted.
	K3sRunStaleAfter = 2 * time.Minute
	// BackupFile says the API is backing up or restoring a database, which an
	// upgrade of k3s would cut. The API writes it again every BackupBeat until
	// it is done; one older than BackupStaleAfter is an API that stopped.
	BackupFile       = "inbox/backup.json"
	BackupBeat       = 30 * time.Second
	BackupStaleAfter = 2 * time.Minute
)

// Backup is BackupFile.
type Backup struct {
	Running bool `json:"running"`
}

// BackupRunning is whether the API is backing up or restoring a database now.
func BackupRunning(f Folder, now time.Time) bool {
	b, at, err := f.Read(BackupFile, MaxRequestBytes)
	var backup Backup
	return err == nil && json.Unmarshal(b, &backup) == nil && backup.Running && now.Sub(at) < BackupStaleAfter
}

// K3sSettings is when a server takes a validated patch of its k3s by itself.
type K3sSettings struct {
	Auto bool `json:"auto"`
	// Hour is the hour of the night it starts at, on the server's clock.
	Hour int `json:"hour"`
}

// DefaultK3sSettings is a server nobody has set.
var DefaultK3sSettings = K3sSettings{Hour: 3}

// ParseK3sSettings reads a cluster.settings request's Args.
func ParseK3sSettings(args map[string]string) (K3sSettings, bool) {
	auto, err := strconv.ParseBool(args["auto"])
	hour, errHour := strconv.Atoi(args["hour"])
	return K3sSettings{Auto: auto, Hour: hour}, err == nil && errHour == nil && hour >= 0 && hour <= 23
}

// Args is s as a cluster.settings request carries it.
func (s K3sSettings) Args() map[string]string {
	return map[string]string{"auto": strconv.FormatBool(s.Auto), "hour": strconv.Itoa(s.Hour)}
}

// K3sReport is where the cluster's k3s stands, as its server's host agent
// reports it.
type K3sReport struct {
	CheckedAt time.Time   `json:"checked_at"`
	Current   string      `json:"current"`
	Settings  K3sSettings `json:"settings"`
	// Next is the validated release an upgrade would move to, empty when there
	// is none.
	Next string `json:"next,omitempty"`
	// NeedsMeshploy is the Meshploy that Next asks for, when this one is older.
	NeedsMeshploy string `json:"needs_meshploy,omitempty"`
	// TooOldFor is the oldest validated release, when Current is too old to
	// move to any: k3s moves one minor at a time.
	TooOldFor string `json:"too_old_for,omitempty"`
	// Machines are the cluster's, its server first.
	Machines []K3sMachine `json:"machines,omitempty"`
	// UpdaterOff says the server starts no upgrade by itself or from the
	// console, until root turns its updater on.
	UpdaterOff bool `json:"updater_off,omitempty"`
	// Reboot names the machines to restart for the last upgrade to be complete.
	Reboot []string `json:"reboot,omitempty"`
	// Behind names the machines that missed it, being off.
	Behind []string `json:"behind,omitempty"`
	// NightBlocked is what keeps the server from taking the patch at night.
	NightBlocked string `json:"night_blocked,omitempty"`
	// Error is why the validated releases could not be read.
	Error string `json:"error,omitempty"`
}

// K3sMachine is one machine of the cluster.
type K3sMachine struct {
	Name    string `json:"name"`
	Server  bool   `json:"server"`
	Version string `json:"version"`
	Online  bool   `json:"online"`
}

// Live reports whether the upgrade is running now.
func (r *K3sRun) Live(now time.Time) bool {
	if r == nil || r.State != RequestRunning {
		return false
	}
	beat, err := time.Parse(time.RFC3339, r.HeartbeatAt)
	return err == nil && now.Sub(beat) < K3sRunStaleAfter
}

// ReadK3s returns the last report and the last upgrade, each nil before there
// is one.
func ReadK3s(f Folder) (*K3sReport, *K3sRun, error) {
	report, err := readJSON[K3sReport](f, statePath(K3sFile))
	if err != nil {
		return nil, nil, err
	}
	run, err := ReadK3sRun(f)
	return report, run, err
}

// ReadK3sRun returns the last upgrade, nil before there is one.
func ReadK3sRun(f Folder) (*K3sRun, error) { return readJSON[K3sRun](f, statePath(K3sRunFile)) }

// K3sRun is one k3s upgrade, written at each step: the console follows it, and
// an upgrade the machine's restart cut short is taken back from it.
type K3sRun struct {
	ID          string `json:"id"`
	State       string `json:"state"` // running, succeeded, failed
	Step        string `json:"step"`
	From        string `json:"from"`
	To          string `json:"to"`
	RequestedBy string `json:"requested_by"`
	StartedAt   string `json:"started_at"`
	HeartbeatAt string `json:"heartbeat_at"`
	FinishedAt  string `json:"finished_at"`
	Error       string `json:"error"`
	// FailedOn names the machine Error is about, when it is about one.
	FailedOn   string `json:"failed_on,omitempty"`
	RolledBack bool   `json:"rolled_back"`
	// ServerMoved and Moved are what has to go back, set before each move.
	ServerMoved bool     `json:"server_moved"`
	Moved       []string `json:"moved,omitempty"`
	// Stranded is a server on another minor than From, for an upgrade that did
	// not succeed: it goes back with the cluster's database, and what changes
	// until then is lost.
	Stranded bool `json:"stranded,omitempty"`
	// Was is what a machine in Moved ran, when it was not From.
	Was map[string]string `json:"was,omitempty"`
	// Skipped were off when the upgrade started, and have not caught up since.
	Skipped []string `json:"skipped,omitempty"`
	// Reboot is the boot each machine must leave for the upgrade to be
	// complete: the kernel keeps the AppArmor profile an earlier containerd
	// loaded, and a new containerd does not replace it.
	Reboot map[string]string `json:"reboot,omitempty"`
	// RebootBefore is what Reboot goes back to with the machines.
	RebootBefore map[string]string `json:"reboot_before,omitempty"`
	// CatchUp is the one machine that moves, while that is what runs: the rest
	// of the cluster stays as the upgrade left it. Once State says it is over,
	// it is a machine that could not go back.
	CatchUp *K3sCatchUp `json:"catch_up,omitempty"`
	// Log is each step with its time.
	Log []string `json:"log,omitempty"`
}

// K3sCatchUp is a machine being brought to the server's release by itself.
type K3sCatchUp struct {
	Machine string `json:"machine"`
	// Back is the release it goes back to when it cannot follow.
	Back string `json:"back"`
	// State and Reboot are the run's state, and the machine's entry in Reboot,
	// before it: both come back with it.
	State  string `json:"state"`
	Reboot string `json:"reboot,omitempty"`
}
