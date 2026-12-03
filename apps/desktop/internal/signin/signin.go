// Package signin signs the app in to an install the way the CLI does: the
// install hands out a code, a person approves it in their browser, and the
// app collects a token. No password passes through the app.
package signin

import (
	"context"
	"errors"
	"time"

	"github.com/meshploy/packages/client"
)

// Start begins a sign-in for this machine, named host in the install's list
// of sign-ins. The person opens VerificationURL and checks it shows UserCode.
func Start(c *client.Client, host string) (client.CLILogin, error) {
	return c.StartCLILogin(host, "")
}

// ErrDenied is a sign-in refused in the browser.
var ErrDenied = errors.New("the sign-in was refused in the browser")

// ErrExpired is a code that ran out before it was approved, or was used.
var ErrExpired = errors.New("the code expired before it was approved; sign in again")

// Wait polls until the sign-in is approved and returns its token, or until
// it is refused, expires, or ctx ends.
func Wait(ctx context.Context, c *client.Client, login client.CLILogin) (string, error) {
	interval := time.Duration(login.Interval) * time.Second
	if interval <= 0 {
		interval = 5 * time.Second
	}
	for {
		if !login.ExpiresAt.IsZero() && time.Now().After(login.ExpiresAt) {
			return "", ErrExpired
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(interval):
		}
		st, err := c.PollCLILogin(login.DeviceCode)
		if errors.Is(err, client.ErrSlowDown) {
			interval += 5 * time.Second
			continue
		}
		if err != nil {
			return "", err
		}
		switch st.Status {
		case "pending":
		case "approved":
			return st.Token, nil
		case "denied":
			return "", ErrDenied
		default:
			return "", ErrExpired
		}
	}
}
