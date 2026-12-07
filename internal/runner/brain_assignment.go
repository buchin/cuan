package runner

import (
	"fmt"
	"strings"
)

// unboundAssignedHarnessReason returns why a claimed task cannot start, or "" when
// it can. A claim that names a runtime (a dedicated agent) but carries no brain
// must fail closed: leasing another harness is how an OpenCode agent silently ran
// on the owner's Antigravity account and reported work done by another brain.
//
// The pool identity (@cuan) names no runtime, so it keeps leasing from the pool.
func unboundAssignedHarnessReason(claim ClaimTaskResponse, agentID string) string {
	harness := strings.TrimSpace(claim.AssignedHarness)
	if harness == "" || strings.TrimSpace(claim.AssignedAccountID) != "" {
		return ""
	}
	who := strings.TrimSpace(agentID)
	if who == "" {
		who = "this agent"
	} else {
		who = fmt.Sprintf("agent %q", who)
	}
	return fmt.Sprintf("%s has no brain bound to it, so it cannot run on its own %s runtime. Reconnect the agent in Settings → Agents to bind its brain.", who, harness)
}
