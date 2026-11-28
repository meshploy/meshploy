package service

import (
	"strings"
	"testing"
	"time"

	"github.com/meshploy/packages/db"
	appk8s "github.com/meshploy/packages/server/k8s"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

// A database is checked again only once it has a newer backup and its last
// check is most of a day (or a week) old: a backup every hour is not a check
// every hour. One never checked is checked, unless its checks are off.
func TestRestoreCheckDue(t *testing.T) {
	now := time.Date(2026, 11, 28, 3, 0, 0, 0, time.UTC)
	day := 24 * time.Hour
	cases := []struct {
		name              string
		every             db.RestoreCheckEvery
		checked, backedUp time.Time
		want              bool
	}{
		{"a day later, a newer backup", db.RestoreChecksDaily, now.Add(-day), now.Add(-time.Hour), true},
		{"a day later, no newer backup", db.RestoreChecksDaily, now.Add(-day), now.Add(-25 * time.Hour), false},
		{"an hour later, a newer backup", db.RestoreChecksDaily, now.Add(-time.Hour), now.Add(-time.Minute), false},
		{"never checked", db.RestoreChecksDaily, time.Time{}, now.Add(-time.Hour), true},
		{"a row from before the setting", "", now.Add(-day), now.Add(-time.Hour), true},
		{"weekly, a day later", db.RestoreChecksWeekly, now.Add(-day), now.Add(-time.Hour), false},
		{"weekly, a week later at the same hour", db.RestoreChecksWeekly, now.Add(-7*day + 10*time.Minute), now.Add(-time.Minute), true},
		{"off, never checked", db.RestoreChecksOff, time.Time{}, now.Add(-time.Hour), false},
		{"off, a week later", db.RestoreChecksOff, now.Add(-7 * day), now.Add(-time.Hour), false},
	}
	for _, c := range cases {
		if got := restoreCheckDue(c.every, c.checked, c.backedUp, now); got != c.want {
			t.Errorf("%s: due=%v, want %v", c.name, got, c.want)
		}
	}
}

// Every engine a backup is taken of can be checked: a copy that answers, and
// a count of what it holds.
func TestEveryBackedUpEngineCanBeChecked(t *testing.T) {
	for _, e := range []db.DatabaseEngine{db.DatabasePostgres, db.DatabaseMySQL, db.DatabaseMongoDB, db.DatabaseClickHouse, db.DatabaseRedis, db.DatabaseDragonfly} {
		if _, err := dumpCmd(e, "u", "app", "p"); err != nil {
			continue
		}
		if _, err := readyCmd(e, "u", "app", "p"); err != nil {
			t.Errorf("%s is backed up but its copy cannot be awaited: %v", e, err)
		}
		if _, err := countCmd(e, "u", "app", "p"); err != nil {
			t.Errorf("%s is backed up but its copy cannot be counted: %v", e, err)
		}
	}
}

// A name with a quote in it stays inside its quotes.
func TestCountCommandsQuoteTheName(t *testing.T) {
	cmd, _ := countCmd(db.DatabaseMySQL, "u", "o'brien", "p")
	if !strings.Contains(cmd[2], `o'"'"''"'"'brien`) {
		t.Errorf("the name is not quoted for SQL and the shell: %s", cmd[2])
	}
}

func TestParseCount(t *testing.T) {
	cases := []struct {
		out    string
		tables int
		rows   int64
		ok     bool
	}{
		{"12 3401\n", 12, 3401, true},
		{"12\t3401\n", 12, 3401, true},
		{"4 1.2e+06", 4, 1200000, true},
		{"0 0", 0, 0, true},
		{"", 0, 0, false},
		{"Warning: something\n", 0, 0, false},
	}
	for _, c := range cases {
		tables, rows, ok := parseCount(c.out)
		if ok != c.ok || tables != c.tables || rows != c.rows {
			t.Errorf("%q: %d %d %v", c.out, tables, rows, ok)
		}
	}
}

// psql goes on past a failed statement: the check reads what it wrote, and
// notices are not errors.
func TestFirstSQLError(t *testing.T) {
	out := "NOTICE:  extension \"plpgsql\" already exists\npsql:<stdin>:52: ERROR:  relation \"users\" already exists\nERROR: later\n"
	if got := firstSQLError(out); got != `psql:<stdin>:52: ERROR:  relation "users" already exists` {
		t.Errorf("got %q", got)
	}
	if got := firstSQLError("NOTICE:  nothing wrong\n"); got != "" {
		t.Errorf("a notice read as an error: %q", got)
	}
}

func TestScratchDisk(t *testing.T) {
	if got := scratchDisk(1 << 20); got != scratchMinDisk {
		t.Errorf("a small backup gets %d", got)
	}
	if got := scratchDisk(1 << 30); got != 20<<30 {
		t.Errorf("a 1 GiB backup gets %d", got)
	}
	if got := scratchDisk(100 << 30); got != scratchMaxDisk {
		t.Errorf("a huge backup gets %d", got)
	}
}

// A scratch copy is capped: it yields the CPU to the node's apps when busy and
// never takes more than one core and 2 GiB when idle.
func TestScratchCopyIsCapped(t *testing.T) {
	r := appk8s.ScratchResources(resource.MustParse("2Gi"))
	if r.Limits.Cpu().String() != "1" || r.Limits.Memory().String() != "2Gi" {
		t.Errorf("limits %v", r.Limits)
	}
	if r.Requests.Cpu().MilliValue() > 100 {
		t.Errorf("a scratch copy asks for %v of CPU", r.Requests.Cpu())
	}
	if _, ok := r.Limits[corev1.ResourceEphemeralStorage]; !ok {
		t.Error("no disk limit")
	}
}
