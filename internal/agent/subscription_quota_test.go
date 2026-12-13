package agent

import (
	"context"
	"os"
	"sort"
	"testing"
)

// makeSubscriptionQuotaBrain mirrors TestBrainPoolOwnerCooldownLeasesAnd-
// Distribution's fixture: an agy subscription-shaped account with on-disk
// credentials so ListProviderAccounts reports CredentialsPresent.
func makeSubscriptionQuotaBrain(t *testing.T, owner string) *ProviderAccount {
	t.Helper()
	p, err := CreateProviderAccount(owner, "quota-brain")
	if err != nil {
		t.Fatal(err)
	}
	home, _ := ProviderAccountHome(owner, p.ID)
	if err := os.MkdirAll(AntigravityConfigDirPath(home), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(AntigravityCredentialsFilePath(home), []byte(`{"access_token":"fixture-credential"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := UpdateProviderAccountSettings(owner, p.ID, p.Label, "gemini-test"); err != nil {
		t.Fatal(err)
	}
	saved, err := GetProviderAccount(owner, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	saved.State = "unknown"
	if err := saveProviderAccount(saved); err != nil {
		t.Fatal(err)
	}
	return saved
}

func stubSubscriptionRemaining(t *testing.T, remaining map[string]struct {
	value float64
	known bool
}) {
	t.Helper()
	original := subscriptionRemainingForAccount
	subscriptionRemainingForAccount = func(_ context.Context, _ string, p *ProviderAccount) (float64, bool) {
		if entry, ok := remaining[p.ID]; ok {
			return entry.value, entry.known
		}
		return 0, false
	}
	subscriptionQuotaCacheMu.Lock()
	subscriptionQuotaCache = map[string]subscriptionQuotaCacheEntry{}
	subscriptionQuotaCacheMu.Unlock()
	t.Cleanup(func() {
		subscriptionRemainingForAccount = original
		subscriptionQuotaCacheMu.Lock()
		subscriptionQuotaCache = map[string]subscriptionQuotaCacheEntry{}
		subscriptionQuotaCacheMu.Unlock()
	})
}

func sortedOwnerProfiles(t *testing.T, owner string) []*ProviderAccount {
	t.Helper()
	profiles, err := ListProviderAccounts(owner)
	if err != nil {
		t.Fatal(err)
	}
	sort.Slice(profiles, func(i, j int) bool { return profiles[i].ID < profiles[j].ID })
	return profiles
}

// seedPointingAt returns the seed whose deterministic rotation starts at the
// given account — the pre-fix winner — so a test can prove the partition,
// not the seed, decides the outcome.
func seedPointingAt(profiles []*ProviderAccount, id string) uint64 {
	for i, p := range profiles {
		if p.ID == id {
			return uint64(i)
		}
	}
	return 0
}

func TestLeaseHealthyBrainDeprioritizesNearlyExhaustedSubscription(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CUAN_ACCOUNT_MAX_SESSIONS", "1")
	low := makeSubscriptionQuotaBrain(t, "owner")
	makeSubscriptionQuotaBrain(t, "owner")
	profiles := sortedOwnerProfiles(t, "owner")
	if len(profiles) != 2 {
		t.Fatalf("expected 2 brains, got %d", len(profiles))
	}
	highID := profiles[0].ID
	if highID == low.ID {
		highID = profiles[1].ID
	}
	stubSubscriptionRemaining(t, map[string]struct {
		value float64
		known bool
	}{
		low.ID: {value: 3, known: true},
		highID: {value: 54, known: true},
	})

	_, selected, release, err := leaseHealthyBrainWithStart("owner", profiles, seedPointingAt(profiles, low.ID), nil, TryLeaseProviderAccountForTask, false)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if selected.ID != highID {
		t.Fatalf("nearly-exhausted account %s leased ahead of healthy %s at 54%%", low.ID, highID)
	}

	// Explicit pinning is the owner's stated choice and is never reordered:
	// the exhausted account leases fine when named directly.
	release()
	if _, pinned, pinRelease, err := LeaseSpecificBrain("owner", low.ID); err != nil || pinned == nil || pinned.ID != low.ID {
		t.Fatalf("explicit pin to the low-quota account changed: pinned=%v err=%v", pinned, err)
	} else {
		pinRelease()
	}
}

func TestLeaseHealthyBrainSubscriptionQuotaFailsOpen(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CUAN_ACCOUNT_MAX_SESSIONS", "1")
	first := makeSubscriptionQuotaBrain(t, "owner")
	makeSubscriptionQuotaBrain(t, "owner")
	profiles := sortedOwnerProfiles(t, "owner")

	lease := func() string {
		_, selected, release, err := leaseHealthyBrainWithStart("owner", profiles, seedPointingAt(profiles, first.ID), nil, TryLeaseProviderAccountForTask, false)
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		return selected.ID
	}

	// Unreadable quota on both accounts: previous seed order stands.
	stubSubscriptionRemaining(t, map[string]struct {
		value float64
		known bool
	}{
		first.ID: {value: 0, known: false},
	})
	if got := lease(); got != first.ID {
		t.Fatalf("unreadable quota changed selection: got %s want seed winner %s", got, first.ID)
	}

	// Both accounts below the threshold: there is no healthier account to
	// prefer, so the seed winner still leases instead of starving everyone.
	otherID := profiles[0].ID
	if otherID == first.ID {
		otherID = profiles[1].ID
	}
	stubSubscriptionRemaining(t, map[string]struct {
		value float64
		known bool
	}{
		first.ID: {value: 3, known: true},
		otherID:  {value: 5, known: true},
	})
	subscriptionQuotaCacheMu.Lock()
	subscriptionQuotaCache = map[string]subscriptionQuotaCacheEntry{}
	subscriptionQuotaCacheMu.Unlock()
	if got := lease(); got != first.ID {
		t.Fatalf("all-accounts-low changed selection: got %s want seed winner %s", got, first.ID)
	}
}

func TestLeaseHealthyBrainSingleLowSubscriptionStillLeases(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CUAN_ACCOUNT_MAX_SESSIONS", "1")
	only := makeSubscriptionQuotaBrain(t, "owner")
	stubSubscriptionRemaining(t, map[string]struct {
		value float64
		known bool
	}{
		only.ID: {value: 3, known: true},
	})
	profiles := sortedOwnerProfiles(t, "owner")
	_, selected, release, err := leaseHealthyBrainWithStart("owner", profiles, 0, nil, TryLeaseProviderAccountForTask, false)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if selected.ID != only.ID {
		t.Fatalf("sole low-quota account not leased: got %s", selected.ID)
	}
}

func TestSubscriptionRemainingHelpers(t *testing.T) {
	if got, ok := subscriptionRemainingFromWindows([]AccountUsageWindow{
		{Window: "primary", DurationMinutes: 300, Remaining: 100},
		{Window: "secondary", DurationMinutes: 10080, Remaining: 3},
	}); !ok || got != 3 {
		t.Fatalf("binding window: got %v,%v want 3,true", got, ok)
	}
	if _, ok := subscriptionRemainingFromWindows(nil); ok {
		t.Fatal("empty windows reported known quota")
	}

	usage := AccountModelUsage{Available: true, Models: []ModelUsage{
		{Model: "gemini-3.8-flash-high", Remaining: 42},
		{Model: "other-model", Remaining: 7},
	}}
	if got, ok := subscriptionRemainingFromModelUsage(usage, "gemini-flash"); !ok || got != 42 {
		t.Fatalf("alias lookup: got %v,%v want 42,true", got, ok)
	}
	if _, ok := subscriptionRemainingFromModelUsage(usage, "missing-model"); ok {
		t.Fatal("missing model reported known quota")
	}
}

func TestSubscriptionRemainingCachedBoundsFetches(t *testing.T) {
	calls := 0
	original := subscriptionRemainingForAccount
	subscriptionRemainingForAccount = func(context.Context, string, *ProviderAccount) (float64, bool) {
		calls++
		return 0, false
	}
	subscriptionQuotaCacheMu.Lock()
	subscriptionQuotaCache = map[string]subscriptionQuotaCacheEntry{}
	subscriptionQuotaCacheMu.Unlock()
	t.Cleanup(func() {
		subscriptionRemainingForAccount = original
		subscriptionQuotaCacheMu.Lock()
		subscriptionQuotaCache = map[string]subscriptionQuotaCacheEntry{}
		subscriptionQuotaCacheMu.Unlock()
	})

	p := &ProviderAccount{ID: "acct_cache"}
	for range 3 {
		if _, known := subscriptionRemainingCached(context.Background(), "owner", p); known {
			t.Fatal("stub reported known quota")
		}
	}
	if calls != 1 {
		t.Fatalf("failed reads not cached: %d fetches for 3 lookups", calls)
	}
	if _, ok := subscriptionQuotaGroup(&ProviderAccount{ID: "byok_x", Provider: "google"}); ok {
		t.Fatal("BYOK-materialised google brain entered a subscription quota group")
	}
	if _, ok := subscriptionQuotaGroup(&ProviderAccount{ID: "acct_y", Provider: "codex", AuthMode: "api_key"}); ok {
		t.Fatal("Codex API-key brain entered the subscription quota group")
	}
}
