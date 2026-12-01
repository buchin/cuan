package runner

import (
	"encoding/json"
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
