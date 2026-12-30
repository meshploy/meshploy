package service

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	db "github.com/meshploy/packages/db"
)

func TestReplacingAPassword(t *testing.T) {
	const old, next = "0123456789abcdef01234567", "Next-pass_word.1"
	long := newPasswordSwap(old, next, []string{"pg-1a2b3c", "pg"}, false)
	short := newPasswordSwap("postgres", next, []string{"pg-1a2b3c", "pg"}, false)
	encoded := newPasswordSwap("p@ss/word:12345", next, []string{"pg"}, false)
	for _, c := range []struct {
		name     string
		swap     passwordSwap
		in, want string
	}{
		{"the value itself", long, old, next},
		{"in a URL", long, "postgres://u:" + old + "@pg:5432/x", "postgres://u:" + next + "@pg:5432/x"},
		{"in a DSN", long, "host=pg password=" + old + " user=u", "host=pg password=" + next + " user=u"},
		{"twice", long, old + "," + old, next + "," + next},
		{"inside a longer word", long, "x" + old + " " + old + "9", "x" + old + " " + old + "9"},
		{"a common one, in this database's URL", short, "postgres://postgres:postgres@pg:5432/postgres", "postgres://postgres:" + next + "@pg:5432/postgres"},
		{"a common one, by its cluster name", short, "postgres://a:postgres@pg-1a2b3c.shop.svc.cluster.local/x", "postgres://a:" + next + "@pg-1a2b3c.shop.svc.cluster.local/x"},
		{"a common one, in another's URL", short, "postgres://postgres:postgres@pg-2/x", "postgres://postgres:postgres@pg-2/x"},
		{"a common one, alone", short, "postgres", "postgres"},
		{"encoded for a URL", encoded, "postgres://u:p%40ss%2Fword%3A12345@pg/x", "postgres://u:" + next + "@pg/x"},
	} {
		if got := c.swap.apply(c.in); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	env, left := short.envBlock("# DB\nPOSTGRES_USER=postgres\nPOSTGRES_PASSWORD=postgres\n")
	if env != "# DB\nPOSTGRES_USER=postgres\nPOSTGRES_PASSWORD=postgres\n" || !left {
		t.Errorf("a common password is left for a person to replace: %q, left %v", env, left)
	}
	if _, left = short.envBlock("POSTGRES_USER=postgres"); left {
		t.Error("a user name is not a password")
	}
}

// TestPasswordChangeOnRealServers changes the password of a real server of
// each engine, then starts it again with the new one, as a change does. Set
// MESHPLOY_PASSWORD_SERVERS=1 to run it: it starts containers with podman, or
// MESHPLOY_CONTAINER_CLI.
func TestPasswordChangeOnRealServers(t *testing.T) {
	if os.Getenv("MESHPLOY_PASSWORD_SERVERS") == "" {
		t.Skip("MESHPLOY_PASSWORD_SERVERS is not set")
	}
	cli := os.Getenv("MESHPLOY_CONTAINER_CLI")
	if cli == "" {
		cli = "podman"
	}
	const next = "N3w-pass_word.~1234"
	for name, c := range map[string]struct {
		engine db.DatabaseEngine
		image  string
		old    string
	}{
		"postgres 17":   {db.DatabasePostgres, "docker.io/library/postgres:17-alpine", `o'ld "p$w\1`},
		"postgres 14":   {db.DatabasePostgres, "docker.io/library/postgres:14-alpine", "oldpassword"},
		"mysql 8.0":     {db.DatabaseMySQL, "docker.io/library/mysql:8.0", `o"ld p$w`},
		"mysql 8.4":     {db.DatabaseMySQL, "docker.io/library/mysql:8.4", "oldpassword"},
		"mongo 8":       {db.DatabaseMongoDB, "docker.io/library/mongo:8", `o'ld "p$w\1`},
		"mongo 4.4":     {db.DatabaseMongoDB, "docker.io/library/mongo:4.4", "oldpassword"},
		"redis 7":       {db.DatabaseRedis, "docker.io/library/redis:7-alpine", "o'ld p$w"},
		"dragonfly":     {db.DatabaseDragonfly, "docker.dragonflydb.io/dragonflydb/dragonfly:v1.27.1", "oldpassword"},
		"clickhouse 25": {db.DatabaseClickHouse, "docker.io/clickhouse/clickhouse-server:25.8", "oldpassword"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctr := "meshploy-pw-" + uuid.NewString()[:8]
			run := func(stdin string, args ...string) (string, error) {
				cmd := exec.Command(cli, args...)
				cmd.Stdin = strings.NewReader(stdin)
				out, err := cmd.CombinedOutput()
				return string(out), err
			}
			sh := func(script string) (string, error) { return run(script, "exec", "-i", ctr, "sh", "-s") }
			dc := db.DatabaseConfig{Engine: c.engine, DBName: "shop", DBUser: "shop-user"}
			start := func(pass string) {
				t.Helper()
				dc.DBPassword = db.EncryptedString(pass)
				args := []string{"run", "-d", "--name", ctr, "-v", ctr + ":" + dbDataPath(c.engine)}
				for _, e := range dbEnvVars(dc) {
					args = append(args, "-e", e.Name+"="+e.Value)
				}
				args = append(args, c.image)
				for _, a := range dbArgs(dc) {
					args = append(args, strings.ReplaceAll(a, "$(REDIS_PASSWORD)", pass))
				}
				if out, err := run("", args...); err != nil {
					t.Fatalf("start: %v\n%s", err, out)
				}
				var out string
				for i := 0; i < 90; i++ {
					var err error
					if out, err = sh(passwordCheckScript(c.engine, dc.DBUser, dc.DBName, pass)); err == nil {
						return
					}
					time.Sleep(time.Second)
				}
				logs, _ := run("", "logs", "--tail", "20", ctr)
				t.Fatalf("does not accept its password: %s\n%s", out, logs)
			}
			refused := func(pass, when string) {
				t.Helper()
				if _, err := sh(passwordCheckScript(c.engine, dc.DBUser, dc.DBName, pass)); err == nil {
					t.Errorf("%s, it accepts a password it should not", when)
				}
			}
			t.Cleanup(func() {
				run("", "rm", "-f", "-t", "2", ctr)
				run("", "volume", "rm", "-f", ctr)
			})

			start(c.old)
			refused(next, "before the change")
			if script := passwordChangeScript(c.engine, dc.DBUser, dc.DBName, c.old, next); script != "" {
				if out, err := sh(script); err != nil {
					t.Fatalf("change: %v\n%s", err, out)
				}
				if out, err := sh(passwordCheckScript(c.engine, dc.DBUser, dc.DBName, next)); err != nil {
					t.Fatalf("the new password is refused: %v\n%s", err, out)
				}
				refused(c.old, "after the change")
				if c.engine == db.DatabaseMySQL {
					if out, err := sh(passwordCheckScript(c.engine, "root", "", next)); err != nil {
						t.Errorf("root keeps the old password: %s", out)
					}
				}
				if logs, _ := run("", "logs", ctr); strings.Contains(logs, next) {
					t.Error("the server's log holds the new password")
				}
				// A change that could not be saved is put back.
				if out, err := sh(passwordChangeScript(c.engine, dc.DBUser, dc.DBName, next, next+"2")); err != nil {
					t.Fatalf("change again: %v\n%s", err, out)
				}
				if out, err := sh(passwordChangeScript(c.engine, dc.DBUser, dc.DBName, next+"2", next)); err != nil {
					t.Fatalf("put back: %v\n%s", err, out)
				}
				// Postgres lets its own container in whatever the password.
				if c.engine != db.DatabasePostgres {
					if _, err := sh(passwordChangeScript(c.engine, dc.DBUser, dc.DBName, "wrong", "Another-pass-1234")); err == nil {
						t.Error("a change signed in with the wrong password succeeded")
					}
				}
			}
			run("", "stop", "-t", "20", ctr)
			run("", "rm", "-f", ctr)
			start(next)
			refused(c.old, "after the restart")
		})
	}
}
