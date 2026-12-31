// The fetcher downloads a model's files into the volume they are served from.
//
// It runs as a job in the project's own namespace and never in the API: the
// addresses are a user's, and the API runs beside Postgres and Headscale. So
// what it may connect to is decided here, on the address each connection
// really goes to, after every redirect and every DNS answer.
//
// What it says on stdout is read by the API: "progress <done> <total>",
// "warning <text>", "error <text>", and last "result <json>".
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		say("error", err.Error())
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	var spec Spec
	if err := json.Unmarshal([]byte(os.Getenv("FETCH_SPEC")), &spec); err != nil {
		return fmt.Errorf("read what to download: %w", err)
	}
	f := &fetcher{spec: spec, token: os.Getenv("FETCH_TOKEN"), client: newClient(allowed), space: diskSpace, say: say}
	files, err := f.fetch(ctx)
	if err != nil {
		return err
	}
	out, err := json.Marshal(files)
	if err != nil {
		return err
	}
	say("result", string(out))
	return nil
}

func say(kind, text string) { fmt.Println(kind, text) }
