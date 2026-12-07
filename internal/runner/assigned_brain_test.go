package runner

import (
	"encoding/json"
	"strings"
	"testing"
)

// A task assigned to a CommandCode agent must reach the worker carrying that
// brain's identity. Before this, the claim carried no assignment, so the runner
// leased any healthy brain and an agent_cc task silently executed on an agy
// brain — the TUI even showed a different model family while doing the work.
func TestClaimCarriesAssignedBrain(t *testing.T) {
	claim := ClaimTaskResponse{
		OwnerID:           "owner-1",
		AssignedAccountID: "acct_commandcode",
		AssignedHarness:   "commandcode",
	}
	raw, err := json.Marshal(claim)
	if err != nil {
		t.Fatal(err)
	}
	var round ClaimTaskResponse
	if err := json.Unmarshal(raw, &round); err != nil {
		t.Fatal(err)
	}
	if round.AssignedAccountID != "acct_commandcode" {
		t.Fatalf("assigned brain did not survive the claim payload: %q", round.AssignedAccountID)
	}
	if round.AssignedHarness != "commandcode" {
		t.Fatalf("assigned harness did not survive the claim payload: %q", round.AssignedHarness)
	}
}

// A claim that names a runtime but no brain must fail closed with an actionable
// message. Before this the runner leased any healthy brain, so the task silently
// executed on another harness with a different account and model family.
func TestUnboundAssignedHarnessFailsClosed(t *testing.T) {
	reason := unboundAssignedHarnessReason(ClaimTaskResponse{
		OwnerID:         "owner-1",
		AssignedHarness: "opencode",
	}, "agent_opencode")
	if reason == "" {
		t.Fatal("opencode claim without a brain must not be executable")
	}
	if !strings.Contains(reason, "opencode") || !strings.Contains(reason, "Settings") {
		t.Fatalf("reason must name the runtime and the repair path, got %q", reason)
	}
}

// A bound brain on the assigned runtime is executable.
func TestBoundAssignedHarnessRuns(t *testing.T) {
	reason := unboundAssignedHarnessReason(ClaimTaskResponse{
		OwnerID:           "owner-1",
		AssignedHarness:   "opencode",
		AssignedAccountID: "byok_opencode",
	}, "agent_opencode")
	if reason != "" {
		t.Fatalf("a bound brain must run, got %q", reason)
	}
}

// The pool identity pins no runtime and must keep the old pool behaviour.
func TestUnassignedClaimKeepsPoolBehaviour(t *testing.T) {
	if reason := unboundAssignedHarnessReason(ClaimTaskResponse{OwnerID: "owner-1"}, "agent_cuan"); reason != "" {
		t.Fatalf("an unassigned claim must lease from the pool, got %q", reason)
	}
}

// An unassigned task must keep the old pool behaviour rather than trying to
// lease an empty account id.
func TestClaimWithoutAssignmentLeasesFromPool(t *testing.T) {
	claim := ClaimTaskResponse{OwnerID: "owner-1"}
	if claim.AssignedAccountID != "" {
		t.Fatalf("expected no assigned brain, got %q", claim.AssignedAccountID)
	}
	raw, _ := json.Marshal(claim)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	if _, present := m["assigned_account_id"]; present {
		t.Fatal("an unassigned claim must not advertise an assigned brain")
	}
}
