package service

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/meshploy/packages/db"
)

// Hooks for node removal tests in package service_test.

// SetHeadscaleForTest points node removal at a test Headscale.
func (s *NodeService) SetHeadscaleForTest(h *HeadscaleService) { s.headscale = h }

// CheckOnlineForTest runs one pass of the node monitor.
func (s *NodeService) CheckOnlineForTest(ctx context.Context) {
	s.checkNodeOnlineStatus(ctx, map[uuid.UUID]bool{})
}

// KeepGivenNameForTest runs the monitor's naming of one node's peer, with the
// node as the monitor read it at the start of its pass.
func (s *NodeService) KeepGivenNameForTest(ctx context.Context, node db.Node, peer HeadscaleNode) {
	s.keepGivenName(ctx, &node, peer)
}

// NoRemovalWaitsForTest makes Remove try Headscale once, without pausing, and
// returns a function that restores the retries.
func NoRemovalWaitsForTest() func() {
	saved := removalRetries
	removalRetries = []time.Duration{0}
	return func() { removalRetries = saved }
}
