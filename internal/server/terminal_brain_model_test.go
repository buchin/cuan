package server

import (
	"testing"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/db"
)

// The brain settings page writes the model onto the provider account, while
// the agent identity keeps the model captured at connect time. Production
// showed a CommandCode terminal launching DeepSeek over and over after the
// account was set to a free stealth model: the terminal read the identity's
// stale copy. The bound account is the setting the owner edits, so terminal
// launches must resolve the model from it.
func TestBoundBrainModelPrefersAccountSettingOverIdentityCopy(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	owner := "owner-bound-model"
	acct, err := agent.EnsureCommandCodeAccount(owner, "CommandCode", "stealth/crux-alpha:free")
	if err != nil {
		t.Fatal(err)
	}
	if err := agent.BindProviderAccount(owner, acct.ID, "agent_cc", "conn_profile_bound_model"); err != nil {
		t.Fatal(err)
	}
	registered := &db.Agent{ID: "agent_cc", ConnectionID: "conn_profile_bound_model", ModelID: "deepseek/deepseek-v4.1-flash"}
	got, bound := boundBrainModel(owner, registered)
	if !bound {
		t.Fatal("bound account not found for agent_cc")
	}
	if got != "stealth/crux-alpha:free" {
		t.Fatalf("model = %q, want the account setting %q (identity copy is stale)", got, "stealth/crux-alpha:free")
	}

	// An identity with no bound account keeps today's behavior: no override.
	unbound := &db.Agent{ID: "agent_other", ConnectionID: "conn_none", ModelID: "deepseek/deepseek-v4.1-flash"}
	if _, bound := boundBrainModel(owner, unbound); bound {
		t.Fatal("unbound identity unexpectedly resolved a brain account")
	}
	if _, bound := boundBrainModel(owner, nil); bound {
		t.Fatal("nil identity resolved a brain account")
	}
	if _, bound := boundBrainModel("", registered); bound {
		t.Fatal("empty owner resolved a brain account")
	}
}
