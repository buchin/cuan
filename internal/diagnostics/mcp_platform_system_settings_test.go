package diagnostics

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func isolateSystemSettingsState(t *testing.T) {
	t.Helper()
	oldClient, oldConfig := globalCuanClient, cachedCuanConfig
	oldDB, oldDBDisabled := platformDB, platformDBDisabled
	globalCuanClient = nil
	cachedCuanConfig = nil
	platformDB = nil
	platformDBDisabled = true
	t.Cleanup(func() {
		globalCuanClient, cachedCuanConfig = oldClient, oldConfig
		platformDB, platformDBDisabled = oldDB, oldDBDisabled
	})
}

func TestGetSystemSettingsUsesConnectedCuanServerMode(t *testing.T) {
	isolateSystemSettingsState(t)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/system/mode" {
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer owner-fixture" {
			t.Fatalf("authorization header = %q", got)
		}
		_ = json.NewEncoder(w).Encode(map[string]string{
			"app_mode":    "studio",
			"version":     "9.1.0",
			"base_domain": "app.example.test",
			"environment": "production",
		})
	}))
	defer api.Close()
	globalCuanClient = &CuanClient{BaseURL: api.URL, AuthToken: "owner-fixture", HTTPClient: api.Client()}
	t.Setenv("CUAN_APP_VERSION", "runtime-version")
	t.Setenv("CUAN_ENV", "mcp-test")
	t.Setenv("BASE_DOMAIN", "runtime.example.test")
	t.Setenv("APP_MODE", "terminal")

	result, err := GetSystemSettings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	settings, ok := result.(map[string]any)
	if !ok {
		t.Fatalf("unexpected result type %T", result)
	}
	platform, ok := settings["platform"].(map[string]any)
	if !ok {
		t.Fatalf("missing platform settings: %#v", settings)
	}
	for key, want := range map[string]string{
		"app_mode":    "studio",
		"version":     "9.1.0",
		"base_domain": "app.example.test",
		"environment": "production",
		"source":      "connected_cuan_api",
	} {
		if got := platform[key]; got != want {
			t.Errorf("platform.%s = %#v, want %q", key, got, want)
		}
	}
	database, ok := settings["database"].(map[string]any)
	if !ok || database["source"] != "mcp_runtime_database" || database["connected"] != false || database["status"] != "disabled_in_mcp_sandbox" {
		t.Fatalf("database provenance or state is unclear: %#v", settings["database"])
	}
	if _, ok := database["note"].(string); !ok {
		t.Fatalf("expected sandbox explanation note on disabled database: %#v", settings["database"])
	}
	if _, exists := settings["counts"]; exists {
		t.Fatalf("unavailable database counts must not be reported as zero: %#v", settings["counts"])
	}
}

func TestGetSystemSettingsLabelsLocalRuntimeWhenCuanAPIIsUnconfigured(t *testing.T) {
	isolateSystemSettingsState(t)
	globalCuanClient = &CuanClient{}
	t.Setenv("CUAN_APP_VERSION", "runtime-version")
	t.Setenv("CUAN_ENV", "mcp-test")
	t.Setenv("BASE_DOMAIN", "runtime.example.test")
	t.Setenv("APP_MODE", "studio")

	result, err := GetSystemSettings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	settings, ok := result.(map[string]any)
	if !ok {
		t.Fatalf("unexpected result type %T", result)
	}
	platform, ok := settings["platform"].(map[string]any)
	if !ok {
		t.Fatalf("missing platform settings: %#v", settings)
	}
	for key, want := range map[string]string{
		"app_mode":    "studio",
		"version":     "runtime-version",
		"base_domain": "runtime.example.test",
		"environment": "mcp-test",
		"source":      "mcp_runtime",
	} {
		if got := platform[key]; got != want {
			t.Errorf("platform.%s = %#v, want %q", key, got, want)
		}
	}
}
