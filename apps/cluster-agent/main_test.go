package main

import (
	"os"
	"os/exec"
	"testing"

	"github.com/stretchr/testify/assert"
)

// Run again with an argument, this test program is the agent.
func TestMain(m *testing.M) {
	if os.Getenv("AS_AGENT") != "" {
		main()
		return
	}
	os.Exit(m.Run())
}

// The CLI upgrades an edge's k3s only when its agent knows this command.
func TestTheAgentSaysItHoldsChangesBack(t *testing.T) {
	agent := func(args ...string) error {
		cmd := exec.Command(os.Args[0], args...)
		cmd.Env = append(os.Environ(), "AS_AGENT=1")
		return cmd.Run()
	}
	assert.NoError(t, agent("holds-for-k3s"))
	assert.Error(t, agent("holds-for-something-else"))
}
