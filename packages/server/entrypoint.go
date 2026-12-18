package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/joho/godotenv"
	"github.com/meshploy/packages/db"
	"github.com/meshploy/packages/server/config"
	"github.com/meshploy/packages/server/service"
	"github.com/meshploy/packages/server/version"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Main is the shared entrypoint for both the CE and EE binaries. The only
// difference between them is which packages have been blank-imported by the
// caller, registering their extensions before this runs.
func Main() {
	_ = godotenv.Load("../../.env")
	if len(os.Args) > 1 && os.Args[1] == "reset-2fa" {
		if err := resetTwoFactor(os.Args[2:]); err != nil {
			fmt.Fprintf(os.Stderr, "reset-2fa: %v\n", err)
			os.Exit(1)
		}
		return
	}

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

// resetTwoFactor is `api reset-2fa <email>`, which `meshploy reset-2fa` runs in
// the API's container: the running API has migrated the database, and nothing
// on the network can ask for this. It prints the name of the person reset.
func resetTwoFactor(args []string) error {
	if len(args) != 1 {
		return errors.New("usage: reset-2fa <email>")
	}
	// The CLI names the database this way; see its resetTwoFactorScript.
	if dsn := os.Getenv("RESET_2FA_DATABASE_URL"); dsn != "" {
		os.Setenv("DATABASE_URL", dsn)
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	db.SetEncryptionKey(cfg.EncryptionKey)
	// GORM logs to stdout, which carries only the name back to the CLI.
	logger.Default = logger.Discard
	database, err := db.Open(cfg.DatabaseURL)
	if err != nil {
		return err
	}
	name, err := service.NewHostAuthService(database, cfg).ResetTOTPFromHost(context.Background(), args[0])
	if err != nil {
		return err
	}
	// Quoted: people choose their name, and this goes to root's terminal.
	fmt.Printf("%q\n", name)
	return nil
}
