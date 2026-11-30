package server

import (
	"net/http/httptest"
	"testing"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/config"
	"github.com/buchin/cuan/internal/project"
)

// A project terminal is persistent and belongs to the brain that started it.
// Opening it for a different brain used to re-attach to the previous harness,
// so testing an OpenCode brain woke agy instead.
func TestProjectTerminalReplacesSessionOfAnotherBrain(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	srv := NewServer(&config.Config{Environment: "testing", AppMode: "studio"}, nil)
	srv.projectSvc = project.NewService(project.NewMemoryStore(), nil, "fixture-secret", t.TempDir())

	const projID = "proj_brain_switch"

	// The terminal is currently serving the agy default.
	srv.recordProjectTerminalBrain(projID, &agent.ProviderAccount{ID: "acct_agy", Label: "AGY", Provider: "agy"}, "")

	// An OpenCode brain asks for the same project terminal.
	r := httptest.NewRequest("GET", "/api/v1/projects/"+projID+"/terminal?account_id=byok_opencode", nil)
	requested := r.URL.Query().Get("account_id")
	active := srv.projectTerminalBrainInfo(projID)
	if active == nil {
		t.Fatal("project terminal has no recorded brain")
	}
	if active.AccountID == requested {
		t.Fatalf("test setup invalid: terminal already belongs to %s", requested)
	}

	// The handler must treat this as a replacement, not an attach. The
	// predicate used by the websocket handler is the contract under test.
	if !srv.projectTerminalBelongsToAnotherBrain(projID, requested) {
		t.Fatal("opening the terminal for another brain would re-attach to the old harness")
	}

	// Re-requesting the same brain keeps the live session.
	if srv.projectTerminalBelongsToAnotherBrain(projID, "acct_agy") {
		t.Fatal("same brain must re-attach instead of restarting the terminal")
	}

	// With no recorded brain (e.g. after a restart) ownership cannot be proven,
	// so the requested brain wins.
	srv.recordProjectTerminalBrain(projID, nil, "")
	if !srv.projectTerminalBelongsToAnotherBrain(projID, "byok_opencode") {
		t.Fatal("unowned terminal must be replaced by the requested brain")
	}

	// No brain requested means ordinary project terminal behaviour is preserved.
	if srv.projectTerminalBelongsToAnotherBrain(projID, "") {
		t.Fatal("terminal without a requested brain must attach normally")
	}
}
