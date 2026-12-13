package server

import (
	"context"
	"testing"

	"github.com/buchin/cuan/internal/agent"
)

func TestProjectTerminalWantsGitLaunch(t *testing.T) {
	cases := []struct {
		name       string
		ownerID    string
		provider   string
		identityOK bool
		want       bool
	}{
		{name: "codex owner with identity", ownerID: "owner-1", provider: "codex", identityOK: true, want: true},
		{name: "identity unresolved keeps publishing off", ownerID: "owner-1", provider: "codex", identityOK: false, want: false},
		{name: "non-codex brain", ownerID: "owner-1", provider: "agy", identityOK: true, want: false},
		{name: "no provider recorded", ownerID: "owner-1", provider: "", identityOK: true, want: false},
		{name: "signed out", ownerID: "", provider: "codex", identityOK: true, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := projectTerminalWantsGitLaunch(tc.ownerID, tc.provider, tc.identityOK); got != tc.want {
				t.Fatalf("wants git launch = %v, want %v", got, tc.want)
			}
		})
	}
}

// A persistent Codex terminal launched before the authorized Git tools were
// approved (or downgraded by a transient identity failure at launch) must be
// recognized as stale on attach; healthy, non-Codex, and not-provable
// sessions must be left alone.
func TestProjectTerminalGitLaunchStale(t *testing.T) {
	s, _ := setupTestChatServer(t)
	ctx := context.Background()
	owner, err := s.authSvc.OwnerIdentity(ctx)
	if err != nil {
		t.Fatalf("owner identity: %v", err)
	}

	s.recordProjectTerminalBrain("proj-stale-codex", &agent.ProviderAccount{
		ID: "acc-codex", Label: "Codex", Provider: "codex",
	}, "gpt-5")
	if !s.projectTerminalGitLaunchStale(ctx, "proj-stale-codex", owner.ID, false) {
		t.Fatal("codex session launched without git approvals must be stale")
	}
	if s.projectTerminalGitLaunchStale(ctx, "proj-stale-codex", owner.ID, true) {
		t.Fatal("codex session launched with git approvals must not be stale")
	}
	if s.projectTerminalGitLaunchStale(ctx, "proj-stale-codex", "missing-owner", false) {
		t.Fatal("unresolvable identity must fail closed and keep the live session")
	}
	if s.projectTerminalGitLaunchStale(ctx, "proj-stale-codex", "", false) {
		t.Fatal("signed-out attach must not replace the session")
	}

	s.recordProjectTerminalBrain("proj-agy", &agent.ProviderAccount{
		ID: "acc-agy", Label: "Agy", Provider: "agy",
	}, "")
	if s.projectTerminalGitLaunchStale(ctx, "proj-agy", owner.ID, false) {
		t.Fatal("non-codex sessions never carry codex git approvals and must not be stale")
	}

	if s.projectTerminalGitLaunchStale(ctx, "proj-never-seen", owner.ID, false) {
		t.Fatal("session with no recorded brain cannot be proven codex")
	}

	// The live session's own harness is ground truth when the routing key has
	// no recorded brain (dedicated task launched explicitly, first attach):
	// its run history names the spawned harness, and that alone must prove a
	// Codex launch without Git approvals stale.
	if !s.projectTerminalSessionGitLaunchStale(ctx, "proj-never-seen", owner.ID, false, "codex") {
		t.Fatal("codex session proven by its own run history must be stale without git approvals")
	}
	if s.projectTerminalSessionGitLaunchStale(ctx, "proj-never-seen", owner.ID, false, "agy") {
		t.Fatal("non-codex session proven by its own run history must not be stale")
	}
	// …and it wins over a recorded brain describing a different terminal:
	// the project-wide brain must not condemn a dedicated agy session.
	if s.projectTerminalSessionGitLaunchStale(ctx, "proj-stale-codex", owner.ID, false, "agy") {
		t.Fatal("session's own non-codex harness must win over the recorded project brain")
	}
	if !s.projectTerminalSessionGitLaunchStale(ctx, "proj-agy", owner.ID, false, "codex") {
		t.Fatal("session's own codex harness must win over the recorded project brain")
	}
}
