package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// healthyBrainFixture creates a signed-in, usable account like the runner
// stall fixtures: credentials on disk and a neutral state, so pool admission
// predicates (not sign-in) decide leasing.
func healthyBrainFixture(t *testing.T, owner, label string, allowFailover bool) *ProviderAccount {
	t.Helper()
	p, err := CreateProviderAccount(owner, label)
	if err != nil {
		t.Fatal(err)
	}
	home, _ := ProviderAccountHome(owner, p.ID)
	if err := os.MkdirAll(AntigravityConfigDirPath(home), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(AntigravityCredentialsFilePath(home), []byte("fixture-credential"), 0600); err != nil {
		t.Fatal(err)
	}
	saved, err := GetProviderAccount(owner, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	saved.State = "unknown"
	saved.AllowFailover = allowFailover
	if err := saveProviderAccount(saved); err != nil {
		t.Fatal(err)
	}
	return saved
}

// A pinned brain may only continue on a backup the owner allowed: the
// failover lease must never borrow a healthy account that never opted in,
// even when it is the only healthy brain besides the cooling assigned one.
func TestLeaseHealthyBrainForTaskFailoverOnlyLeasesOptedInBackups(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	primary := healthyBrainFixture(t, "owner", "primary", false)
	backup := healthyBrainFixture(t, "owner", "backup", true)

	if !HasHealthyFailoverBrain("owner", primary.ID) {
		t.Fatal("opted-in healthy backup not reported available")
	}
	if HasHealthyFailoverBrain("owner", backup.ID) {
		t.Fatal("non-opted-in primary reported as failover brain")
	}

	_, brain, release, err := LeaseHealthyBrainForTaskFailover("owner", map[string]bool{BrainRouteKey(primary.ID, primary.ExecutionModelID()): true})
	if err != nil || brain == nil {
		t.Fatalf("failover lease failed: %v", err)
	}
	if brain.ID != backup.ID {
		release()
		t.Fatalf("failover lease borrowed non-consenting brain %s, want backup %s", brain.ID, backup.ID)
	}
	release()

	// Cooling the only opted-in backup removes the failover option entirely:
	// no healthy brain may be substituted in its place.
	if err := RecordProviderRouteStall("owner", backup.ID, "", 15*time.Minute); err != nil {
		t.Fatal(err)
	}
	if HasHealthyFailoverBrain("owner", primary.ID) {
		t.Fatal("cooling backup still reported available")
	}
	if _, _, _, err := LeaseHealthyBrainForTaskFailover("owner", nil); !errors.Is(err, ErrBrainCapacity) {
		t.Fatalf("failover lease with cooling backup err=%v, want capacity", err)
	}
}

// Catalog fallback selection for a vision request: free vision models rank
// ahead of paid ones, cooling and text-only entries are skipped, and the
// primary model is never re-offered as its own fallback.
func TestPickCatalogFallbackModelPrefersFreeVision(t *testing.T) {
	p := &ProviderAccount{
		ID: "acct_cc", Provider: "commandcode", ModelID: "deepseek/deepseek-v4-pro",
		ModelCooldowns: map[string]time.Time{"free/paids-vision:free": time.Now().Add(time.Hour)},
	}
	models := []ModelInfo{
		{ID: "deepseek/deepseek-v4-pro"}, // primary, text
		{ID: "paid/claude-vision", SupportsVision: true},
		{ID: "free/paids-vision:free", SupportsVision: true}, // cooling
		{ID: "free/deepseek-vision:free", SupportsVision: true},
		{ID: "free/text-only:free"},
	}
	if got := pickCatalogFallbackModel("owner", p, models, true); got != "free/deepseek-vision:free" {
		t.Fatalf("vision catalog fallback=%q, want free deepseek vision", got)
	}
	if got := pickCatalogFallbackModel("owner", p, models, false); got != "free/deepseek-vision:free" {
		t.Fatalf("non-vision catalog fallback=%q, want first free usable model", got)
	}

	// No ":free" vision id exists in this catalog (production CommandCode):
	// the alphabetically-first vision id is a frontier paid model outside
	// the plan, and leasing it hung every attempt at the stall ceiling.
	// Flash-class vision must outrank it.
	flashModels := []ModelInfo{
		{ID: "deepseek/deepseek-v4-pro"},
		{ID: "claude-opus-4-7", SupportsVision: true},
		{ID: "deepseek/deepseek-v4-flash-vision-exp", SupportsVision: true},
		{ID: "google/gemini-3.8-flash", SupportsVision: true},
	}
	if got := pickCatalogFallbackModel("owner", p, flashModels, true); got != "deepseek/deepseek-v4-flash-vision-exp" {
		t.Fatalf("vision catalog fallback=%q, want flash-class vision ahead of frontier paid", got)
	}
}

// Production 2026-12-11: the only vision-capable brains (@pin5/@tim5/@dm agy
// Auto) were unavailable/quota-limited until Dec 13–15, while the healthy
// CommandCode brain sat pinned to a text-only primary with a text-only
// configured fallback — so every vision-classified task (Media/CV/eliminasi
// DoDs mention screenshots) died at admission with provider_capacity. The
// account consented to model fallback (AllowModelFallback) and its catalog
// holds vision models: a vision lease must reach one instead of reporting
// no capacity.
func TestLeaseHealthyBrainForTaskVisionUsesCatalogFallback(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	p, err := CreateProviderAccount("owner", "CommandCode")
	if err != nil {
		t.Fatal(err)
	}
	home, _ := ProviderAccountHome("owner", p.ID)
	if err := os.MkdirAll(filepath.Join(home, ".commandcode"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(CommandCodeAuthFilePath(home), []byte(`{"apiKey":"fixture","userId":"fixture"}`), 0600); err != nil {
		t.Fatal(err)
	}
	saved, err := GetProviderAccount("owner", p.ID)
	if err != nil {
		t.Fatal(err)
	}
	saved.Provider = "commandcode"
	saved.State = "unknown"
	saved.ModelID = "deepseek/deepseek-v4-pro"
	saved.FallbackModelID = "commandcode-default"
	saved.AllowModelFallback = true
	saved.ModelCooldowns = map[string]time.Time{}
	if err := saveProviderAccount(saved); err != nil {
		t.Fatal(err)
	}

	_, brain, release, err := LeaseHealthyBrainForTask("owner", nil, true)
	if err != nil || brain == nil {
		t.Fatalf("vision lease failed despite catalog vision fallback: %v", err)
	}
	model := brain.ExecutionModelID()
	release()
	if model == "deepseek/deepseek-v4-pro" || model == "commandcode-default" {
		t.Fatalf("vision lease selected text-only route %q", model)
	}
	if !AccountModelReadsImages(context.Background(), "owner", brain.ID, "commandcode", model) {
		t.Fatalf("vision lease selected non-vision model %q", model)
	}

	// Without the owner's fallback consent the same account must refuse:
	// catalog discovery never overrides AllowModelFallback=false.
	if _, err := SetProviderAccountModelFallback("owner", p.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := LeaseHealthyBrainForTask("owner", nil, true); !errors.Is(err, ErrBrainCapacity) {
		t.Fatalf("vision lease without fallback consent err=%v, want capacity", err)
	}
}

// A configured vision fallback on any account must outrank catalog
// discovery on every account: guessing from a subscription catalog can
// name a paid model outside the plan, which hangs until the stall
// watchdog benches it (production 2026-12-12: Menu Media inspection
// burned 7m on gemini-3.1-flash-lite via catalog pick). The lease cursor
// rotates account order per call, so run several leases — tiering, not
// cursor luck, must decide.
func TestLeaseVisionPrefersConfiguredFallbackOverCatalogGuess(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	makeAccount := func(label, fallback string) *ProviderAccount {
		t.Helper()
		p, err := CreateProviderAccount("owner", label)
		if err != nil {
			t.Fatal(err)
		}
		home, _ := ProviderAccountHome("owner", p.ID)
		if err := os.MkdirAll(filepath.Join(home, ".commandcode"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(CommandCodeAuthFilePath(home), []byte(`{"apiKey":"fixture","userId":"fixture"}`), 0600); err != nil {
			t.Fatal(err)
		}
		saved, err := GetProviderAccount("owner", p.ID)
		if err != nil {
			t.Fatal(err)
		}
		saved.Provider = "commandcode"
		saved.State = "unknown"
		saved.ModelID = "deepseek/deepseek-v4-pro"
		saved.FallbackModelID = fallback
		saved.AllowModelFallback = true
		saved.ModelCooldowns = map[string]time.Time{}
		if err := saveProviderAccount(saved); err != nil {
			t.Fatal(err)
		}
		return saved
	}
	catalogOnly := makeAccount("catalog-only", "commandcode-default")
	configured := makeAccount("configured", "deepseek/deepseek-v4-flash-vision-exp")

	for i := 0; i < 3; i++ {
		_, brain, release, err := LeaseHealthyBrainForTask("owner", nil, true)
		if err != nil || brain == nil {
			t.Fatalf("vision lease %d failed: %v", i, err)
		}
		model := brain.ExecutionModelID()
		if brain.ID != configured.ID {
			release()
			t.Fatalf("vision lease %d picked catalog-guess account %s (model %q), want configured account %s first", i, catalogOnly.ID, model, configured.ID)
		}
		if model != "deepseek/deepseek-v4-flash-vision-exp" {
			release()
			t.Fatalf("vision lease %d model=%q, want configured vision fallback", i, model)
		}
		release()
	}
}
