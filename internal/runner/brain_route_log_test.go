package runner

import (
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/agent"
)

// "agent 'agy'" in the runner start line is the adapter, not the brain that did
// the work. Without the route, a task that behaves like a log-only stream cannot
// be told apart from one with a real interactive terminal — which is exactly the
// confusion behind "ketik tidak masuk".
func TestBrainRouteLabelNamesProviderAccountAndModel(t *testing.T) {
	brain := &agent.ProviderAccount{ID: "acct_1", Provider: "commandcode", Label: "CommandCode Pro", ModelID: "deepseek/v4"}
	label, interactive := describeBrainRoute(brain, brain.ExecutionModelID())
	if !strings.Contains(label, "commandcode") {
		t.Fatalf("route must name the provider: %q", label)
	}
	if !strings.Contains(label, "CommandCode Pro") {
		t.Fatalf("route must name the account: %q", label)
	}
	if interactive {
		t.Fatal("a print-mode harness brain is not an interactive terminal")
	}
	if !strings.Contains(label, "deepseek") {
		t.Fatalf("route must name the model: %q", label)
	}
}

func TestBrainRouteMarksAnInteractivePtyBrain(t *testing.T) {
	for _, provider := range []string{"agy", "antigravity"} {
		brain := &agent.ProviderAccount{ID: "acct_x", Provider: provider, Label: "Primary"}
		if _, interactive := describeBrainRoute(brain, "model-x"); !interactive {
			t.Fatalf("%s runs in a PTY and must be reported as interactive", provider)
		}
	}
	// A BYOK Google brain is a harness CLI, not the native Antigravity PTY.
	byok := &agent.ProviderAccount{ID: "byok_google_1", Provider: "google", Label: "BYOK"}
	if _, interactive := describeBrainRoute(byok, "model-y"); interactive {
		t.Fatal("a byok google brain must not be reported as an interactive terminal")
	}
}

func TestBrainRouteOmitsAnEmptyLabel(t *testing.T) {
	brain := &agent.ProviderAccount{ID: "acct_z", Provider: "codex"}
	label, _ := describeBrainRoute(brain, "")
	if label != "codex" {
		t.Fatalf("an unlabelled brain must still name its provider: %q", label)
	}
}
