package agent

import (
	"reflect"
	"testing"
)

// The Antigravity catalog publishes one brain in several effort tiers. Plain
// alphabetical order put "-high" first, so every catalog-wide fallback silently
// ran the most expensive tier and the picker marked it as the default.
func TestSortModelsForUsePrefersBalancedTier(t *testing.T) {
	ids := []string{
		"gemini-4-hydrogen-high",
		"gemini-4-hydrogen-low",
		"gemini-4-hydrogen-medium",
		"gemini-4-hydrogen-xhigh",
	}
	SortModelsForUse(ids)
	want := []string{
		"gemini-4-hydrogen-medium",
		"gemini-4-hydrogen-high",
		"gemini-4-hydrogen-low",
		"gemini-4-hydrogen-xhigh",
	}
	if !reflect.DeepEqual(ids, want) {
		t.Fatalf("tier order = %v, want %v", ids, want)
	}
}

func TestSortModelsForUseKeepsNonTieredOrder(t *testing.T) {
	ids := []string{"gpt-oss-120b-mediumx", "claude-sonnet-4-6", "gemini-3-flash"}
	SortModelsForUse(ids)
	want := []string{"claude-sonnet-4-6", "gemini-3-flash", "gpt-oss-120b-mediumx"}
	if !reflect.DeepEqual(ids, want) {
		t.Fatalf("non-tiered order should stay alphabetical, got %v", ids)
	}
}

// The CLI's own catalog is the only truth about which ids exist. The default
// marker must follow it (balanced tier) instead of naming an id from an older
// release that the installed CLI now rejects.
func TestParseAGYModelsOutputMarksBalancedTierAsDefault(t *testing.T) {
	output := `Fetching available models...
gemini-4-hydrogen-high	Gemini 4 Hydrogen (High)
gemini-4-hydrogen-xhigh	Gemini 4 Hydrogen (XHigh)
gemini-4-hydrogen-medium	Gemini 4 Hydrogen (Medium)
gemini-4-hydrogen-low	Gemini 4 Hydrogen (Low)
`
	models := ParseAGYModelsOutput(output)
	if len(models) != 4 {
		t.Fatalf("expected 4 models, got %d", len(models))
	}
	defaults := []string{}
	for _, m := range models {
		if m.IsDefault {
			defaults = append(defaults, m.ID)
		}
	}
	if len(defaults) != 1 || defaults[0] != "gemini-4-hydrogen-medium" {
		t.Fatalf("default should be the balanced tier, got %v", defaults)
	}
}

// Free catalog ids follow the providers' naming conventions; a fallback that
// must run while every subscription is limited has to find them without
// walking a hundred paid ids first.
func TestIsFreeModelID(t *testing.T) {
	for _, id := range []string{
		"reflection/beam:free",
		"stealth/crux-alpha:free",
		"meta-llama/llama-3.1-8b-instruct:free",
		"openrouter/free",
		"some-model-free",
		"  REFLECTION/BEAM:FREE  ",
	} {
		if !IsFreeModelID(id) {
			t.Fatalf("%q should be recognised as a free model", id)
		}
	}
	for _, id := range []string{
		"",
		"deepseek/deepseek-v4-flash",
		"gemini-3.8-flash-medium",
		"freedom-1",
		"freeform-model",
		"openrouter/free-answer",
	} {
		if IsFreeModelID(id) {
			t.Fatalf("%q must not be treated as a free model", id)
		}
	}
}

// A retired id must be recognised wherever a model could be pinned, so callers
// choose Auto instead of handing the CLI an id its release dropped.
func TestIsRetiredModelID(t *testing.T) {
	for _, id := range []string{
		"gemini-1.5-pro",
		"gemini-1.5-flash",
		"gemini-2.5-pro",
		"gemini-3.8-flash-high",
		"gemini-3.8-flash-medium",
		"  GEMINI-1.5-PRO  ",
	} {
		if !IsRetiredModelID(id) {
			t.Fatalf("%q should be retired", id)
		}
	}
	for _, id := range []string{"", "gemini-4-hydrogen-medium", "deepseek-flash", "claude-sonnet-5-5", "conn_profile_abc"} {
		if IsRetiredModelID(id) {
			t.Fatalf("%q must not be treated as retired", id)
		}
	}
}
