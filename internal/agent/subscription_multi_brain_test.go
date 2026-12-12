package agent

import (
	"strings"
	"testing"
)

// A second subscription on the same provider must never reuse the first
// brain's account (and its private HOME sign-in). The old helper matched by
// owner+provider only, so adding a second Claude subscription silently handed
// back the first brain — the same class of bug the BYOK discriminator fixed.
func TestTwoCLIHarnessSubscriptionBrainsCoexist(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	owner := "owner-sub-multi"

	first, err := EnsureCLIHarnessSubscriptionAccount(owner, "claude", "Claude Work", "claude-sonnet")
	if err != nil {
		t.Fatal(err)
	}
	second, err := EnsureCLIHarnessSubscriptionAccount(owner, "claude", "Claude Personal", "claude-opus")
	if err != nil {
		t.Fatal(err)
	}
	if first.ID == second.ID {
		t.Fatalf("second subscription reused the first brain: both are %q", first.ID)
	}
	if first.Label != "Claude Work" || first.ModelID != "claude-sonnet" {
		t.Fatalf("first brain was overwritten: label=%q model=%q", first.Label, first.ModelID)
	}

	// An identical resubmission — a retry after a lost response — reconciles.
	again, err := EnsureCLIHarnessSubscriptionAccount(owner, "claude", "Claude Work", "claude-sonnet")
	if err != nil {
		t.Fatal(err)
	}
	if again.ID != first.ID {
		t.Fatalf("identical retry minted a duplicate brain: %q != %q", again.ID, first.ID)
	}

	all, err := ListProviderAccounts(owner)
	if err != nil {
		t.Fatal(err)
	}
	claude := 0
	for _, a := range all {
		if a.Provider == "claude" {
			claude++
		}
	}
	if claude != 2 {
		t.Fatalf("expected both Claude subscription brains to coexist, got %d", claude)
	}
}

// The Add form defaults the label to the provider's own name. A specific brain
// already recorded under a real label must not be adopted by a generic-label
// call, and a generic second brain on a different model is named after its
// model so the pair stays distinguishable.
func TestGenericLabelSubscriptionDoesNotAdoptSpecificBrain(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	owner := "owner-sub-generic"

	specific, err := EnsureCLIHarnessSubscriptionAccount(owner, "claude", "Claude Work", "claude-sonnet")
	if err != nil {
		t.Fatal(err)
	}
	generic, err := EnsureCLIHarnessSubscriptionAccount(owner, "claude", "Claude", "claude-opus")
	if err != nil {
		t.Fatal(err)
	}
	if generic.ID == specific.ID {
		t.Fatal("generic-label brain adopted the specific-label brain")
	}
	if generic.Label == "Claude" || !strings.Contains(strings.ToLower(generic.Label), "claude-opus") {
		t.Fatalf("second generic brain must be named after its model, got %q", generic.Label)
	}

	// Retrying the generic call reconciles to the distinguished brain.
	again, err := EnsureCLIHarnessSubscriptionAccount(owner, "claude", "Claude", "claude-opus")
	if err != nil {
		t.Fatal(err)
	}
	if again.ID != generic.ID {
		t.Fatalf("identical generic retry minted a new brain: %q != %q", again.ID, generic.ID)
	}
}

// Same rule on the native CommandCode subscription path: distinct label/model
// pairs are distinct brains; an identical retry reconciles.
func TestTwoCommandCodeSubscriptionBrainsCoexist(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	owner := "owner-cc-multi"

	first, err := EnsureCommandCodeAccount(owner, "CommandCode Work", "model-a")
	if err != nil {
		t.Fatal(err)
	}
	second, err := EnsureCommandCodeAccount(owner, "CommandCode Personal", "model-b")
	if err != nil {
		t.Fatal(err)
	}
	if first.ID == second.ID {
		t.Fatalf("second CommandCode subscription reused the first brain: both are %q", first.ID)
	}
	if first.Label != "CommandCode Work" || first.ModelID != "model-a" {
		t.Fatalf("first CommandCode brain was overwritten: label=%q model=%q", first.Label, first.ModelID)
	}

	again, err := EnsureCommandCodeAccount(owner, "CommandCode Work", "model-a")
	if err != nil {
		t.Fatal(err)
	}
	if again.ID != first.ID {
		t.Fatalf("identical retry minted a duplicate CommandCode brain: %q != %q", again.ID, first.ID)
	}
}
