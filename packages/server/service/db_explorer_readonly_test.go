package service

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/meshploy/packages/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	tcwait "github.com/testcontainers/testcontainers-go/wait"
)

// startDatabase runs image for the test and returns its address. Without a
// container runtime the test is skipped, but on CI it fails.
func startDatabase(t *testing.T, image, port string, env map[string]string, ready tcwait.Strategy) string {
	t.Helper()
	ctx := context.Background()
	ctr, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{Started: true,
		ContainerRequest: testcontainers.ContainerRequest{Image: image, ExposedPorts: []string{port}, Env: env, WaitingFor: ready}})
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatalf("no %s: %v", image, err)
		}
		t.Skipf("no container runtime for %s (%v)", image, err)
	}
	t.Cleanup(func() { _ = ctr.Terminate(context.Background()) })
	addr, err := ctr.Endpoint(ctx, "")
	require.NoError(t, err)
	return addr
}

// Read-only is all that a person who may only view a database has: nothing
// that writes goes through under it.
func TestAReadOnlyQueryWritesNothing(t *testing.T) {
	ctx := context.Background()
	s := &DBExplorerService{}

	for _, image := range []string{"redis:7-alpine", "docker.dragonflydb.io/dragonflydb/dragonfly:v1.27.1"} {
		t.Run(image, func(t *testing.T) {
			t.Parallel()
			addr := startDatabase(t, image, "6379/tcp", nil, tcwait.ForListeningPort("6379/tcp"))
			run := func(command string, readOnly bool) (string, error) {
				res, err := s.redisQuery(ctx, &db.DatabaseConfig{}, addr, command, readOnly)
				if err != nil {
					return "", err
				}
				return res.Rows[0][0].(string), nil
			}
			_, err := run("SET kept yes", false)
			require.NoError(t, err)
			for _, command := range []string{"FLUSHALL", "flushall", "SET kept no", "DEL kept", "EVAL return(redis.call('flushall')) 0", "NOSUCH"} {
				_, err := run(command, true)
				require.ErrorContains(t, err, "is not a command that only reads", command)
			}
			for command, want := range map[string]string{"GET kept": "yes", "get kept": "yes", "DBSIZE": "1", "PING": "PONG"} {
				got, err := run(command, true)
				require.NoError(t, err, command)
				require.Equal(t, want, got, command)
			}
			_, err = run("INFO server", true)
			require.NoError(t, err)
		})
	}

	for _, image := range []string{"postgres:14-alpine", "postgres:17-alpine"} {
		t.Run(image, func(t *testing.T) {
			t.Parallel()
			addr := startDatabase(t, image, "5432/tcp",
				map[string]string{"POSTGRES_USER": "app", "POSTGRES_PASSWORD": "p", "POSTGRES_DB": "app"},
				tcwait.ForLog("ready to accept connections").WithOccurrence(2).WithStartupTimeout(time.Minute))
			dc := &db.DatabaseConfig{DBUser: "app", DBPassword: "p", DBName: "app"}
			for _, query := range []string{
				"CREATE SCHEMA other", "CREATE TABLE other.kept (a INT)", "INSERT INTO other.kept VALUES (1)",
			} {
				_, err := s.pgQuery(ctx, dc, addr, query, false)
				require.NoError(t, err, query)
			}
			for _, query := range []string{
				"DROP TABLE other.kept", "TRUNCATE other.kept", "DELETE FROM other.kept", "CREATE TABLE more (a INT)",
				"COPY (SELECT 1) TO PROGRAM 'touch /tmp/proof'", "COPY (SELECT 1) TO '/tmp/proof'",
				"DO $$ BEGIN COPY (SELECT 1) TO PROGRAM 'touch /tmp/proof'; END $$",
				"-- SELECT\nCOPY (SELECT 1) TO PROGRAM 'touch /tmp/proof'", "--\rCOPY (SELECT 1) TO PROGRAM 'touch /tmp/proof' --\nSELECT 1",
				"/* /* */ SELECT */ COPY (SELECT 1) TO PROGRAM 'touch /tmp/proof'",
				"WITH gone AS (DELETE FROM other.kept RETURNING a) SELECT a FROM gone", "EXPLAIN ANALYZE DELETE FROM other.kept",
				"SELECT a INTO more FROM other.kept", "SELECT 1; COPY (SELECT 1) TO PROGRAM 'touch /tmp/proof'", "",
				"SET ROLE app", "SELECT 1; DROP TABLE other.kept",
			} {
				_, err := s.pgQuery(ctx, dc, addr, query, true)
				assert.Error(t, err, query)
			}
			_, err := s.pgQuery(ctx, dc, addr, "SELECT 1/0", false)
			require.ErrorContains(t, err, "division by zero", "an error while it runs is not lost")
			for _, query := range []string{
				"SELECT a FROM other.kept", "  select a from other.kept;", "-- mine\n/* and yours */ (SELECT a FROM other.kept)",
				"WITH k AS (SELECT a FROM other.kept) SELECT a FROM k", "TABLE other.kept", "VALUES (1)", "SHOW server_version", "EXPLAIN SELECT 1",
			} {
				res, err := s.pgQuery(ctx, dc, addr, query, true)
				require.NoError(t, err, query)
				require.Equal(t, 1, res.Count, query)
			}
		})
	}

	t.Run("mysql", func(t *testing.T) {
		t.Parallel()
		addr := startDatabase(t, "mysql:8.0", "3306/tcp",
			map[string]string{"MYSQL_RANDOM_ROOT_PASSWORD": "1", "MYSQL_DATABASE": "app", "MYSQL_USER": "app", "MYSQL_PASSWORD": "p"},
			tcwait.ForLog("ready for connections").WithOccurrence(4).WithStartupTimeout(2*time.Minute))
		dc := &db.DatabaseConfig{DBUser: "app", DBPassword: "p", DBName: "app"}
		for _, query := range []string{"CREATE TABLE kept (a INT)", "INSERT INTO kept VALUES (1)"} {
			_, err := s.mysqlQuery(ctx, dc, addr, query, false)
			require.NoError(t, err, query)
		}
		for _, query := range []string{"DELETE FROM kept", "TRUNCATE kept", "DROP TABLE kept", "CREATE TABLE more (a INT)"} {
			_, err := s.mysqlQuery(ctx, dc, addr, query, true)
			require.Error(t, err, query)
		}
		res, err := s.mysqlQuery(ctx, dc, addr, "SELECT a FROM kept", true)
		require.NoError(t, err)
		require.Equal(t, 1, res.Count)
	})
}
