package server

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/joho/godotenv"
	"github.com/meshploy/packages/db"
	"github.com/meshploy/packages/server/config"
	"github.com/meshploy/packages/server/version"
	"gorm.io/gorm"
)

// Main is the shared entrypoint for both the CE and EE binaries. The only
// difference between them is which packages have been blank-imported by the
// caller, registering their extensions before this runs.
func Main() {
	_ = godotenv.Load("../../.env")

	version.Edition = detectEdition()
	log.Printf("edition: %s", version.Edition)

	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("config: %v", err)
	}

	db.SetEncryptionKey(cfg.EncryptionKey)

	var database *gorm.DB
	deadline := time.Now().Add(60 * time.Second)
	for {
		database, err = db.Open(cfg.DatabaseURL)
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			log.Fatalf("database: failed to connect after 60s: %v", err)
		}
		log.Printf("database: not ready, retrying in 2s: %v", err)
		time.Sleep(2 * time.Second)
	}

	if err := db.Migrate(database); err != nil {
		log.Fatalf("migrate: %v", err)
	}

	srv := New(cfg, database)
	log.Printf("API listening on %s", srv.Addr)
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatal(err)
		}
	}()

	// Stopped (an upgrade, a restart), the API finishes its requests and
	// closes its runner pools' sessions with GitHub before it exits, inside
	// the ten seconds a container is given.
	sig, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	<-sig.Done()
	log.Printf("API stopping")
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
	stopBackground(4 * time.Second)
}
