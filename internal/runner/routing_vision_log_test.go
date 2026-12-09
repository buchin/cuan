package runner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/agent"
)

// readRunnerSource reads a repository file relative to the module root.
func readRunnerSource(t *testing.T, rel string) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(root, rel))
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	return string(b)
}

// Whether an attempt was gated on reading images decides which brains were even
// candidates, and that used to be invisible: a task whose text mentions a
// screenshot ran on a text brain, and nothing said whether the gate fired or the
// rotation simply picked that brain. One line of fact settles it.
func TestRoutingLogStatesTheVisionGateAndTheBrain(t *testing.T) {
	source := readRunnerSource(t, "internal/runner/execution_pty.go")
	for _, required := range []string{
		"images required",
		"images not required",
		"Routing: %s; brain %s reads images: %v.",
		"agent.ModelReadsImages(brain.Provider, activeModel)",
	} {
		if !strings.Contains(source, required) {
			t.Fatalf("routing must record %q so a chosen brain can be explained later", required)
		}
	}
	if !strings.Contains(source, "if claim.RequiresVision {") {
		t.Fatal("the gate line must come from the claim, not from an assumption")
	}
}

// The same predicate must decide the label and the candidate filter; otherwise the
// log can contradict what actually ran. The lease asks AccountModelReadsImages,
// which itself asks the generic ModelReadsImages predicate first and only then
// falls back to the BYOK account's own endpoint catalog for gateway/router ids.
func TestRoutingUsesTheSamePredicateAsTheLease(t *testing.T) {
	pool := readRunnerSource(t, "internal/agent/brain_pool.go")
	if strings.Contains(pool, "requiresVision[0] && model != \"\" && !IsModelVisionCapable") {
		t.Fatal("the lease still filters with name inference only; it must ask the vision predicate")
	}
	if !strings.Contains(pool, "AccountModelReadsImages(context.Background(), owner, p.ID, p.Provider, model)") {
		t.Fatal("the lease must filter candidates through AccountModelReadsImages")
	}
	runnable := readRunnerSource(t, "internal/agent/runnable_models.go")
	if !strings.Contains(runnable, "if ModelReadsImages(provider, modelID) {") {
		t.Fatal("AccountModelReadsImages must delegate to the generic ModelReadsImages predicate the routing label uses")
	}
	_ = agent.ProviderOpenCode
}
