// Package testpg starts the throwaway Postgres the server's tests run on when
// DATABASE_URL names none.
package testpg

import (
	"context"

	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
)

// Start runs Postgres in a container and returns its address and how to stop
// it. Its data is in memory: no volume is made, so a run that is killed or
// times out leaves nothing behind, and the tests run faster. The caller stops
// it explicitly: os.Exit skips deferred calls.
func Start(ctx context.Context) (dsn string, stop func(), err error) {
	ctr, err := tcpostgres.Run(ctx,
		"postgres:16-alpine",
		tcpostgres.WithDatabase("meshploy_test"),
		tcpostgres.WithUsername("test"),
		tcpostgres.WithPassword("test"),
		tcpostgres.WithSQLDriver("pgx"),
		testcontainers.WithTmpfs(map[string]string{"/var/lib/postgresql/data": "rw"}),
		testcontainers.WithWaitStrategy(
			wait.ForLog("database system is ready to accept connections").WithOccurrence(2),
		),
	)
	if err != nil {
		return "", nil, err
	}
	stop = func() { _ = ctr.Terminate(context.Background()) }
	if dsn, err = ctr.ConnectionString(ctx, "sslmode=disable"); err != nil {
		stop()
		return "", nil, err
	}
	return dsn, stop, nil
}
