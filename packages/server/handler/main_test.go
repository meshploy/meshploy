package handler

import (
	"context"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/meshploy/packages/db"
	"github.com/meshploy/packages/server/internal/testpg"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// The Postgres the package's tests that need a database run on, one per run.

var authzDBSeq atomic.Int64

var (
	authzOnce sync.Once
	authzStop func()
	authzDSN  string
	authzErr  error
)

// TestMain stops the Postgres a test started, if one did.
func TestMain(m *testing.M) {
	code := m.Run()
	if authzStop != nil {
		authzStop()
	}
	os.Exit(code)
}

// authzPostgres is DATABASE_URL, or else the server tests' own Postgres
// (testpg), started for the run on the first test that needs one. Without a container runtime the test is skipped, but
// on CI it fails: skipped there, it would guard nothing.
func authzPostgres(t *testing.T) string {
	if dsn := os.Getenv("DATABASE_URL"); dsn != "" {
		return dsn
	}
	authzOnce.Do(func() { authzDSN, authzStop, authzErr = testpg.Start(context.Background()) })
	if authzErr != nil {
		if os.Getenv("CI") != "" {
			t.Fatalf("no Postgres for a DB-backed test: %v", authzErr)
		}
		t.Skipf("no DATABASE_URL and no container runtime (%v): skipping DB-backed test", authzErr)
	}
	return authzDSN
}

// newAuthzTestDB creates an isolated database for one test, on authzPostgres.
func newAuthzTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := authzPostgres(t)
	db.SetEncryptionKey("test-encryption-key-32-chars!!!!!")

	name := fmt.Sprintf("meshploy_authz_%d", authzDBSeq.Add(1))
	root, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	root.Exec("DROP DATABASE IF EXISTS " + name)
	if err := root.Exec("CREATE DATABASE " + name).Error; err != nil {
		t.Fatalf("create database: %v", err)
	}
	if sqlDB, _ := root.DB(); sqlDB != nil {
		sqlDB.Close()
	}

	// Swap the database name in the DSN.
	i := len(dsn) - 1
	for i >= 0 && dsn[i] != '/' {
		i--
	}
	isolated := dsn[:i+1] + name + "?sslmode=disable"

	conn, err := gorm.Open(postgres.Open(isolated), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatalf("connect isolated: %v", err)
	}
	if err := db.Migrate(conn); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	t.Cleanup(func() {
		if sqlDB, _ := conn.DB(); sqlDB != nil {
			sqlDB.Close()
		}
	})
	return conn
}
