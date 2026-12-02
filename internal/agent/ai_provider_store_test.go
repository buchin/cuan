package agent

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAIProviderStore_SaveAndGet(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "cuan-ai-store-test-*")
	if err != nil {
		t.Fatalf("mkdir temp failed: %v", err)
	}
	defer os.RemoveAll(tempDir)

	filePath := filepath.Join(tempDir, "ai-providers.json")
	store := NewAIProviderStore(filePath)

	// Encrypt a test key
	encKey, err := EncryptCredential("sk-test-deepseek-1234567890abcdef")
	if err != nil {
		t.Fatalf("EncryptCredential failed: %v", err)
	}

	err = store.SaveConfig(AIProviderConfig{
		ID:              "deepseek",
		Mode:            "byok",
		EncryptedAPIKey: encKey,
		DefaultModel:    "deepseek-chat",
		Enabled:         true,
	})
	if err != nil {
		t.Fatalf("SaveConfig failed: %v", err)
	}

	// Verify persistence: create new store instance pointing to same file
	store2 := NewAIProviderStore(filePath)
	cfg := store2.GetConfig("deepseek")
	if cfg.ID != "deepseek" || cfg.Mode != "byok" || cfg.DefaultModel != "deepseek-chat" {
		t.Errorf("unexpected config: %+v", cfg)
	}

	decrypted, err := store2.GetDecryptedAPIKey("deepseek")
	if err != nil {
		t.Fatalf("GetDecryptedAPIKey failed: %v", err)
	}
	if decrypted != "sk-test-deepseek-1234567890abcdef" {
		t.Errorf("decrypted key mismatch, got %q", decrypted)
	}

	// Export catalog DTO
	dtos := store2.ExportCatalogDTO(nil, nil)
	if len(dtos) == 0 {
		t.Fatal("expected non-empty catalog DTOs")
	}

	var dsDTO *AIProviderDTO
	for i := range dtos {
		if dtos[i].ID == "deepseek" {
			dsDTO = &dtos[i]
			break
		}
	}
	if dsDTO == nil {
		t.Fatal("deepseek DTO not found in catalog")
	}
	if !dsDTO.HasAPIKey {
		t.Errorf("expected HasAPIKey to be true")
	}
	if dsDTO.APIKeyMasked != "sk-...cdef" {
		t.Errorf("expected masked key 'sk-...cdef', got %q", dsDTO.APIKeyMasked)
	}
	if dsDTO.Status != "ready" {
		t.Errorf("expected status 'ready', got %q", dsDTO.Status)
	}
}

// The default store represents one file under ConfigHome. Caching the first root
// for the whole process made every later reader share that file: a provider
// configured by one test appeared in the next, and tests that did not isolate
// HOME wrote into the developer's real ~/.local/share/cuan.
func TestDefaultProviderStoreFollowsConfigHome(t *testing.T) {
	firstHome, secondHome := t.TempDir(), t.TempDir()

	t.Setenv("HOME", firstHome)
	if err := DefaultAIProviderStore().SaveConfig(AIProviderConfig{ID: "deepseek", Mode: "byok", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	firstPath := filepath.Join(firstHome, ".local", "share", "cuan", "ai-providers.json")
	if _, err := os.Stat(firstPath); err != nil {
		t.Fatalf("store did not write under its own config root: %v", err)
	}

	t.Setenv("HOME", secondHome)
	// GetConfig synthesises defaults for an unconfigured provider, so absence is
	// proven by the stored key and timestamp rather than an empty id.
	if cfg := DefaultAIProviderStore().GetConfig("deepseek"); cfg.EncryptedAPIKey != "" || !cfg.UpdatedAt.IsZero() {
		t.Fatalf("a provider configured under another config root leaked in: %+v", cfg)
	}
	if _, err := os.Stat(filepath.Join(secondHome, ".local", "share", "cuan", "ai-providers.json")); !os.IsNotExist(err) {
		t.Fatalf("store reused the first root instead of resolving the current one: %v", err)
	}

	t.Setenv("HOME", firstHome)
	if cfg := DefaultAIProviderStore().GetConfig("deepseek"); cfg.UpdatedAt.IsZero() {
		t.Fatalf("returning to a config root lost its provider: %+v", cfg)
	}
}

// The binary manager caches a HOME-derived directory for the same reason and
// must follow the active config root too.
func TestDefaultBinaryManagerFollowsConfigHome(t *testing.T) {
	firstHome, secondHome := t.TempDir(), t.TempDir()
	t.Setenv("HOME", firstHome)
	if got := DefaultBinaryManager().BinDir(); got != filepath.Join(firstHome, ".local", "bin") {
		t.Fatalf("bin dir %q does not belong to the first config root", got)
	}
	t.Setenv("HOME", secondHome)
	if got := DefaultBinaryManager().BinDir(); got != filepath.Join(secondHome, ".local", "bin") {
		t.Fatalf("bin dir %q still points at another config root", got)
	}
}
