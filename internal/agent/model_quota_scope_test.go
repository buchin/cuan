package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestModelQuotaResetKeepsOtherModelUsableInNativePool(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	p, err := CreateProviderAccount("owner", "Connected brain")
	if err != nil {
		t.Fatal(err)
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
	if _, err = UpdateProviderAccountSettings("owner", p.ID, p.Label, "gemini-test"); err != nil {
		t.Fatal(err)
	}
	if err = RecordProviderModelQuotaWithDuration("owner", p.ID, "gemini-test", 40*time.Hour); err != nil {
		t.Fatal(err)
	}
	actual, err := GetProviderAccount("owner", p.ID)
	if err != nil || actual.State == "quota_limited" || time.Until(actual.ModelCooldowns["gemini-test"]) < 39*time.Hour {
		t.Fatal("model reset became account block or lost duration", actual, err)
	}
	if _, _, release, err := LeaseHealthyBrainForTask("owner", nil); !errors.Is(err, ErrBrainCapacity) {
		if release != nil {
			release()
		}
		t.Fatal("known exhausted model admitted", err)
	}
	if _, err = UpdateProviderAccountSettings("owner", p.ID, p.Label, "claude-sonnet-test"); err != nil {
		t.Fatal(err)
	}
	_, selected, release, err := LeaseHealthyBrainForTask("owner", nil)
	if err != nil {
		t.Fatal("Gemini quota blocked Sonnet", err)
	}
	if selected.ID != p.ID || selected.ModelID != "claude-sonnet-test" {
		t.Fatal("wrong route", selected)
	}
	release()
	if err = RecordProviderModelQuotaWithDuration("owner", p.ID, "", time.Hour); err != nil {
		t.Fatal(err)
	}
	_, _, release, err = LeaseHealthyBrainForTask("owner", nil)
	if err != nil {
		t.Fatal("Auto cooldown blocked explicit Sonnet", err)
	}
	release()
	if _, err = UpdateProviderAccountSettings("owner", p.ID, p.Label, ""); err != nil {
		t.Fatal(err)
	}
	if _, _, release, err := LeaseHealthyBrainForTask("owner", nil); !errors.Is(err, ErrBrainCapacity) {
		if release != nil {
			release()
		}
		t.Fatal("cooled Auto route admitted", err)
	}
}

// A readiness probe runs real inference in the brain's own HOME, so a pass is
// fresh proof the account can answer now. Antigravity quota is account-wide, so
// a model cooldown is only a backoff after an account-level refusal. Clearing
// just the configured model's key left every working catalog model of that same
// brain cooled from one old exhaustion event: verify kept passing while the pool
// still had no usable route, and retrying the message changed nothing.
func TestVerifyClearsAccountWideCooldownsAfterPassingProbe(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	p, err := CreateProviderAccount("owner", "Cooled brain")
	if err != nil {
		t.Fatal(err)
	}
	home, _ := ProviderAccountHome("owner", p.ID)
	if err := os.MkdirAll(AntigravityConfigDirPath(home), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(AntigravityCredentialsFilePath(home), []byte(`{"token":{"access_token":"fixture-verification-token"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	p.State = "unknown"
	if err := saveProviderAccount(p); err != nil {
		t.Fatal(err)
	}
	// The configured model is a retired id the CLI no longer accepts; the working
	// models are separate catalog ids, all left in a long backoff.
	if _, err = UpdateProviderAccountSettings("owner", p.ID, p.Label, "gemini-3.8-flash-medium"); err != nil {
		t.Fatal(err)
	}
	for _, model := range []string{"gemini-3.8-flash-medium", "gemini-4-hydrogen-high", "gemini-4-hydrogen-medium"} {
		if err = RecordProviderModelQuotaWithDuration("owner", p.ID, model, 20*time.Hour); err != nil {
			t.Fatal(err)
		}
	}

	bin := t.TempDir()
	// Reject the retired id exactly like the real CLI; answer every other model.
	script := `#!/bin/sh
for a in "$@"; do
  if [ "$a" = "gemini-3.8-flash-medium" ]; then
    echo 'error: invalid model selection: model gemini-3.8-flash-medium is not recognized as a known model or custom model in settings' >&2
    exit 1
  fi
done
echo CUAN_AUTH_OK
`
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))

	verified, err := VerifyProviderAccount(context.Background(), "owner", p.ID)
	if err != nil || verified.State != "verified" {
		t.Fatalf("a stale model id was reported as an outage: %+v %v", verified, err)
	}
	now := time.Now()
	for model, until := range verified.ModelCooldowns {
		if until.After(now) {
			t.Fatalf("passing probe left %q cooled until %s; the pool still has no route", model, until)
		}
	}
}

func TestRecordProviderModelQuotaSupportsSlashedProviderModels(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	acct, err := EnsureCommandCodeAccount("owner", "CommandCode", "deepseek/deepseek-v4.1-flash")
	if err != nil {
		t.Fatal(err)
	}
	for _, model := range []string{
		"deepseek/deepseek-v4.1-flash",
		"reflection/beam:free",
		"apimurah/deepseek-v4.1-flash-1017",
	} {
		if !IsTextModel(model) {
			t.Fatalf("expected IsTextModel(%q) to be true", model)
		}
		if err := RecordProviderModelQuotaWithDuration("owner", acct.ID, model, 2*time.Hour); err != nil {
			t.Fatalf("RecordProviderModelQuotaWithDuration(%q) failed: %v", model, err)
		}
	}
	if IsTextModel("openai/dall-e-3") || IsTextModel("google/image-gen") || IsTextModel("bad model!") {
		t.Fatal("non-text or malformed model id unexpectedly accepted")
	}
}
