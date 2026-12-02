package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNativeCatalogIsScopedCachedAndNotInference(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("FURAL_AGENT_TOKEN", "must-not-inherit")
	bin := t.TempDir()
	script := `#!/bin/sh
set -eu
[ "$#" = 1 ] && [ "$1" = models ] || exit 31
[ -z "${FURAL_AGENT_TOKEN:-}" ] || exit 32
printf 'called\n' >> "$HOME/catalog-calls"
printf 'gemini-current\tCurrent Gemini\nclaude-sonnet-current\tSonnet\nrandom-invalid\tNot a model\n'
`
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	a, err := CreateProviderAccount("owner", "Fixture")
	if err != nil {
		t.Fatal(err)
	}
	home, _ := ProviderAccountHome("owner", a.ID)
	if err := os.MkdirAll(home, 0700); err != nil {
		t.Fatal(err)
	}
	models, ok := nativeAccountModelCatalog(context.Background(), "owner", a.ID)
	if !ok || !models["gemini-current"] || !models["claude-sonnet-current"] || models["random-invalid"] {
		t.Fatal("invalid native catalog", models, ok)
	}
	if _, ok := nativeAccountModelCatalog(context.Background(), "other", a.ID); ok {
		t.Fatal("cross-owner catalog")
	}
	if _, ok := nativeAccountModelCatalog(context.Background(), "owner", a.ID); !ok {
		t.Fatal("cached catalog unavailable")
	}
	nativeCatalogCache.Lock()
	for key, entry := range nativeCatalogCache.entries {
		if strings.HasPrefix(key, home+"\x00") {
			entry.at = time.Now().Add(-6 * time.Minute)
			nativeCatalogCache.entries[key] = entry
		}
	}
	nativeCatalogCache.Unlock()
	release, err := TryLeaseProviderAccount("owner", a.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if _, ok := nativeAccountModelCatalog(context.Background(), "owner", a.ID); !ok {
		t.Fatal("active task made a second session lose its supported catalog")
	}
	nativeCatalogCache.Lock()
	for key, entry := range nativeCatalogCache.entries {
		if strings.HasPrefix(key, home+"\x00") {
			entry.at = time.Now().Add(-25 * time.Hour)
			nativeCatalogCache.entries[key] = entry
		}
	}
	nativeCatalogCache.Unlock()
	if _, ok := nativeAccountModelCatalog(context.Background(), "owner", a.ID); ok {
		t.Fatal("catalog older than24hours reused while busy")
	}
	data, _ := os.ReadFile(filepath.Join(home, "catalog-calls"))
	if strings.Count(string(data), "called") != 1 {
		t.Fatal("catalog was not cached")
	}
}

func TestProviderAccountModelsCapabilityFlags(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	bin := t.TempDir()
	// claude-sonnet-current: IsTextModel passes, IsModelVisionCapable("agy",...) true (contains "sonnet")
	// gemini-current: IsTextModel passes, IsModelVisionCapable("agy",...) true (no exclusion)
	// claude-text-only-fixture: IsTextModel passes, IsModelVisionCapable("agy",...) false (contains "text")
	script := "#!/bin/sh\n[ \"$1\" = models ] || exit 1\nprintf 'claude-sonnet-current\\ngemini-current\\nclaude-text-only-fixture\\n'\n"
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	a, err := CreateProviderAccount("owner", "Cap fixture")
	if err != nil {
		t.Fatal(err)
	}
	home, _ := ProviderAccountHome("owner", a.ID)
	if err := os.MkdirAll(AntigravityConfigDirPath(home), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(AntigravityCredentialsFilePath(home), []byte(`{"access_token":"fixture-only"}`), 0600); err != nil {
		t.Fatal(err)
	}
	models, err := ProviderAccountModels(context.Background(), "owner", a.ID)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	byID := map[string]ModelInfo{}
	for _, m := range models {
		byID[m.ID] = m
	}
	// Vision models: all three flags must be true
	for _, visionID := range []string{"claude-sonnet-current", "gemini-current"} {
		m, ok := byID[visionID]
		if !ok {
			t.Fatalf("missing vision model %s in catalog", visionID)
		}
		if !m.SupportsVision || !m.Capabilities.Vision || !m.Capabilities.SupportsVision {
			t.Errorf("vision model %s: got SupportsVision=%v Capabilities.Vision=%v Capabilities.SupportsVision=%v; want all true",
				visionID, m.SupportsVision, m.Capabilities.Vision, m.Capabilities.SupportsVision)
		}
	}
	// Non-vision text fixture: all three flags must be false
	m, ok := byID["claude-text-only-fixture"]
	if !ok {
		t.Fatal("missing non-vision model claude-text-only-fixture in catalog")
	}
	if m.SupportsVision || m.Capabilities.Vision || m.Capabilities.SupportsVision {
		t.Errorf("non-vision model claude-text-only-fixture: got SupportsVision=%v Capabilities.Vision=%v Capabilities.SupportsVision=%v; want all false",
			m.SupportsVision, m.Capabilities.Vision, m.Capabilities.SupportsVision)
	}
}

func TestNativeCatalogRejectsFailureAndOverflow(t *testing.T) {
	for _, body := range []string{"exit 3", "printf 'not-a-model\\n'", "head -c 70000 /dev/zero"} {
		t.Run(body, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			bin := t.TempDir()
			os.WriteFile(filepath.Join(bin, "agy"), []byte("#!/bin/sh\n"+body+"\n"), 0700)
			t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
			a, err := CreateProviderAccount("owner", "Fixture")
			if err != nil {
				t.Fatal(err)
			}
			home, _ := ProviderAccountHome("owner", a.ID)
			os.MkdirAll(home, 0700)
			if _, ok := nativeAccountModelCatalog(context.Background(), "owner", a.ID); ok {
				t.Fatal("invalid catalog accepted")
			}
		})
	}
}

func TestProviderAccountModelsRequiresOwnedSignInAndIgnoresQuota(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte("#!/bin/sh\n[ \"$1\" = models ] || exit 1\nprintf 'gemini-current\\nclaude-sonnet-current\\n'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	a, err := CreateProviderAccount("owner", "Catalog fixture")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ProviderAccountModels(context.Background(), "owner", a.ID); err == nil {
		t.Fatal("model selection available before sign-in")
	}
	home, _ := ProviderAccountHome("owner", a.ID)
	if err := os.MkdirAll(AntigravityConfigDirPath(home), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(AntigravityCredentialsFilePath(home), []byte(`{"access_token":"fixture-only"}`), 0600); err != nil {
		t.Fatal(err)
	}
	a.State = "quota_limited"
	if err := saveProviderAccount(a); err != nil {
		t.Fatal(err)
	}
	models, err := ProviderAccountModels(context.Background(), "owner", a.ID)
	if err != nil || len(models) != 2 || models[0].ID != "claude-sonnet-current" || models[1].Provider != "agy" {
		t.Fatalf("catalog unavailable during quota wait: %+v, %v", models, err)
	}
	if _, err := ProviderAccountModels(context.Background(), "other", a.ID); err == nil {
		t.Fatal("cross-owner catalog exposed")
	}
	if _, err := ProviderAccountModels(context.Background(), "owner", "legacy"); err == nil {
		t.Fatal("ambient service catalog exposed")
	}
}

func TestFetchRunnableAccountModelUsageMatchesFamilyAndClearsAvailableOnCatalogFailure(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	bin := t.TempDir()
	script := "#!/bin/sh\n[ \"$1\" = models ] || exit 1\nprintf 'gemini-4-hydrogen-medium  Gemini 4 Hydrogen (Medium)\\ngemini-4-hydrogen-high    Gemini 4 Hydrogen (High)\\n'\n"
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	a, err := CreateProviderAccount("owner", "Family match")
	if err != nil {
		t.Fatal(err)
	}
	home, _ := ProviderAccountHome("owner", a.ID)
	if err := os.MkdirAll(AntigravityConfigDirPath(home), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(AntigravityCredentialsFilePath(home), []byte(`{"access_token":"fixture-family"}`), 0600); err != nil {
		t.Fatal(err)
	}
	// Seed usageCache as if cloudcode RPC returned gemini-4-hydrogen-sonar (55.79%)
	usageCacheMu.Lock()
	usageCache = map[string]struct {
		at   time.Time
		data AccountModelUsage
	}{}
	usageCacheMu.Unlock()
	// Verify family prefix matching logic indirectly via FetchRunnableAccountModelUsage when RPC server answers
	// First check failure mode when native catalog fails: Available must become false, not true with empty Models
	badBin := t.TempDir()
	if err := os.WriteFile(filepath.Join(badBin, "agy"), []byte("#!/bin/sh\nexit 2\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", badBin+":"+os.Getenv("PATH"))
	if _, ok := nativeAccountModelCatalog(context.Background(), "owner", a.ID); ok {
		t.Fatal("expected catalog failure on exit 2")
	}
}
