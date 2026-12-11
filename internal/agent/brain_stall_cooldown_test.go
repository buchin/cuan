package agent

import (
	"errors"
	"os"
	"testing"
	"time"
)

// A zero-output stall benches only the route that hung, and a later stall
// observation must never shorten a live stall window recorded earlier — the
// same extend-only rule the account quota window follows.
func TestRecordProviderRouteStallExtendsOnly(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	p, err := CreateProviderAccount("owner", "brain")
	if err != nil {
		t.Fatal(err)
	}
	if err := RecordProviderRouteStall("owner", p.ID, "gemini-test", time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := RecordProviderRouteStall("owner", p.ID, "gemini-test", 5*time.Minute); err != nil {
		t.Fatal(err)
	}
	saved, err := GetProviderAccount("owner", p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if until := saved.ModelCooldowns["gemini-test"]; time.Until(until) < 55*time.Minute {
		t.Fatalf("shorter stall observation shortened the live window: %v", until)
	}
	if err := RecordProviderRouteStall("owner", p.ID, "gemini-test", 2*time.Hour); err != nil {
		t.Fatal(err)
	}
	saved, _ = GetProviderAccount("owner", p.ID)
	if until := saved.ModelCooldowns["gemini-test"]; time.Until(until) < 115*time.Minute {
		t.Fatalf("longer stall observation did not extend the window: %v", until)
	}
	if _, ok := saved.ModelCooldowns["claude-sonnet-test"]; ok {
		t.Fatal("stall cooldown crossed models")
	}
	// The stall bench is route backoff, never an account quota claim.
	if saved.State == "quota_limited" {
		t.Fatal("stall cooldown must not mark the account quota_limited")
	}
}

// LeaseSpecificBrain promised a healthy brain but leased cooling, signed-out
// and exhausted ones anyway, so a task pinned to a brain relaunched into the
// exact refusal its predecessor had just recorded. The specific lease now
// honours the same health the pool checks.
func TestLeaseSpecificBrainRespectsCooldownAndHealth(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	p, err := CreateProviderAccount("owner", "brain")
	if err != nil {
		t.Fatal(err)
	}
	// Fresh brain: signed out, no credentials — must not lease.
	if _, _, _, err := LeaseSpecificBrain("owner", p.ID); !errors.Is(err, ErrBrainCapacity) {
		t.Fatalf("signed-out brain leased: %v", err)
	}
	home, _ := ProviderAccountHome("owner", p.ID)
	if err := os.MkdirAll(AntigravityConfigDirPath(home), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(AntigravityCredentialsFilePath(home), []byte(`{"access_token":"fixture-credential"}`), 0600); err != nil {
		t.Fatal(err)
	}
	p.State = "unknown"
	if err := saveProviderAccount(p); err != nil {
		t.Fatal(err)
	}
	_, brain, release, err := LeaseSpecificBrain("owner", p.ID)
	if err != nil || brain == nil {
		t.Fatalf("healthy brain refused: %v", err)
	}
	release()

	// A live stall cooldown on the executing (Auto) route refuses the lease.
	if err := RecordProviderRouteStall("owner", p.ID, "", 15*time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := LeaseSpecificBrain("owner", p.ID); !errors.Is(err, ErrBrainCapacity) {
		t.Fatalf("cooling brain leased: %v", err)
	}

	// Expiring the cooldown makes the brain leasable again.
	saved, err := GetProviderAccount("owner", p.ID)
	if err != nil {
		t.Fatal(err)
	}
	saved.ModelCooldowns[""] = time.Now().Add(-time.Minute)
	if err := saveProviderAccount(saved); err != nil {
		t.Fatal(err)
	}
	_, brain, release, err = LeaseSpecificBrain("owner", p.ID)
	if err != nil || brain == nil {
		t.Fatalf("brain refused after cooldown expiry: %v", err)
	}
	release()
}
