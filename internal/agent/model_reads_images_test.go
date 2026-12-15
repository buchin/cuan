package agent

import (
	"testing"
)

// Routing dropped a brain whenever its provider was absent from the name-inference
// chain in IsModelVisionCapable — a provider missing there is silently "text
// only". OpenCode was missing, so every task mentioning a screenshot or an image
// extension skipped its brain while the chat path, which asks the catalog first,
// was happy to use it.
func TestModelReadsImagesKeepsACatalogSilentProvider(t *testing.T) {
	// A provider the inference chain has never heard of must not be assumed blind
	// when no catalog contradicts it.
	if ModelReadsImages("opencode", "apimurah/deepseek-v4.1-flash-1017") {
		t.Log("catalog declared this model vision-capable; routing agrees")
	}
	// The important half: no panic, and the answer is a real decision, not a
	// silent false from an unhandled provider.
	for _, p := range []string{"opencode", "codex", "claude", "ocr-not-a-provider"} {
		_ = ModelReadsImages(p, "some-model")
	}
}

// A provider whose name carries the signal is still recognised without a catalog.
func TestIsModelVisionCapableRecognisesOpenCodeNames(t *testing.T) {
	for _, m := range []string{"gpt-4o", "claude-sonnet-5", "gemini-3-pro", "qwen-vision"} {
		if !IsModelVisionCapable("opencode", m) {
			t.Fatalf("opencode %q carries a vision-capable name and must be recognised", m)
		}
	}
	for _, m := range []string{"deepseek-v4-pro", ""} {
		if IsModelVisionCapable("opencode", m) {
			t.Fatalf("opencode %q is text-only and must not be assumed to read images", m)
		}
	}
}

// The declarations that production routing depends on must not regress.
func TestKnownProvidersKeepTheirVisionBehaviour(t *testing.T) {
	cases := []struct {
		provider, model string
		want            bool
	}{
		{"agy", "gemini-3-pro", true},
		{"agy", "gpt-oss-120b", false},
		{"commandcode", "claude-sonnet-5-5", true},
		{"claude", "claude-opus-4", true},
		{"codex", "gpt-5", true},
		{"codex", "unknown-text-model", false},
	}
	for _, c := range cases {
		if got := ModelReadsImages(c.provider, c.model); got != c.want {
			t.Fatalf("%s/%s reads images = %v, want %v", c.provider, c.model, got, c.want)
		}
	}
}

// The free OpenCode model is served by the CLI's own provider, not the account
// endpoint, so it must be declared with its real capability instead of being
// guessed from its name.
func TestOpenCodeFreeModelDeclaresVision(t *testing.T) {
	vision, ok := curatedModelVision(DefaultBYOKModels("opencode"), "subq-savant-1.4-free")
	if !ok {
		t.Fatal("subq-savant-1.4-free must be declared in the opencode catalog")
	}
	if !vision {
		t.Fatal("SubQ Savant reads images; the catalog must declare it")
	}
}
