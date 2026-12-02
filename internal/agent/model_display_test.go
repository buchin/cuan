package agent

import "testing"

func TestModelDisplayNamePrefersCatalogLabel(t *testing.T) {
	DefaultCatalogCache().Set("agy", []ModelInfo{
		{ID: "gemini-3.8-flash-medium", Name: "gemini-3.8-flash-medium", DisplayName: "Gemini 3.8 Flash (Medium)"},
		{ID: "claude-opus-4-6-thinking", Name: "claude-opus-4-6-thinking", DisplayName: "Claude Opus 4.6 (Thinking)"},
	})
	t.Cleanup(func() { DefaultCatalogCache().Invalidate("agy") })

	if got := ModelDisplayName("agy", "gemini-3.8-flash-medium"); got != "Gemini 3.8 Flash (Medium)" {
		t.Fatalf("catalog label not used: %q", got)
	}
	if got := ModelDisplayName("antigravity", "claude-opus-4-6-thinking"); got != "Claude Opus 4.6 (Thinking)" {
		t.Fatalf("provider alias did not reach the same catalog: %q", got)
	}
	// A profile-qualified id names the model after the hash.
	if got := ModelDisplayName("agy", "agy#gemini-3.8-flash-medium"); got != "Gemini 3.8 Flash (Medium)" {
		t.Fatalf("profile-qualified id not resolved: %q", got)
	}
}

func TestModelDisplayNameHumanizesWithoutCatalog(t *testing.T) {
	DefaultCatalogCache().Invalidate("opencode")
	for id, want := range map[string]string{
		"deepseek-flash":        "DeepSeek Flash",
		"gpt-oss-120b-medium":   "GPT OSS 120b Medium",
		"models/gemini-1.5-pro": "Gemini 1.5 Pro",
		"claude-sonnet-4-6":     "Claude Sonnet 4 6",
		"":                      "",
	} {
		if got := ModelDisplayName("opencode", id); got != want {
			t.Fatalf("ModelDisplayName(%q) = %q, want %q", id, got, want)
		}
	}
}
