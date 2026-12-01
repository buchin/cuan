package agent

import (
	"net/url"
	"os"
	"path/filepath"
	"testing"
)

// Full production shape of a CommandCode connect: start login, the CLI writes a
// sign-in into a private HOME after the browser finishes, then the brain reads as
// runnable. This drives the real CLI (link capture, own HOME, bridge) and only
// stubs the completion the provider would perform.
func TestCommandCodeConnectEndToEndMakesBrainRunnable(t *testing.T) {
	if _, err := commandCodeLookPath(); err != nil {
		t.Skip("CommandCode CLI is not installed")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)

	s := StartCommandCodeAuth("owner-e2e")
	if s.AuthURL == "" {
		t.Fatalf("connecting produced no link: %q", s.Message)
	}
	brainHome, err := ProviderAccountHome("owner-e2e", s.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	if IsCommandCodeLoggedInInDir(brainHome) {
		t.Fatal("login must not pre-populate the brain's HOME before the browser finishes")
	}

	// The provider redirects the browser to Cuan, which forwards the values to the
	// CLI's own listener. Forwarding proves the bridge answers on the captured
	// port; the CLI (or the provider) then writes auth.json into the brain HOME.
	if err := ForwardCommandCodeCallback(s.ID, url.Values{"state": {"e2e"}}); err != nil {
		t.Fatalf("Cuan could not forward the provider callback to the CLI listener: %v", err)
	}

	// Represent the provider-verified sign-in the CLI persists, then confirm.
	if err := os.MkdirAll(filepath.Join(brainHome, ".commandcode"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(CommandCodeAuthFilePath(brainHome), []byte(`{"apiKey":"user_e2e_key_1234567890","userId":"e2e"}`), 0600); err != nil {
		t.Fatal(err)
	}
	done, err := CompleteCommandCodeAuth(s.ID, "owner-e2e", true, true, "connected")
	if err != nil {
		t.Fatal(err)
	}
	if !done.Verified {
		t.Fatalf("a sign-in present in the brain HOME must verify: %q", done.Message)
	}

	// The brain the pool will lease is now runnable and points at that HOME.
	brain, err := GetProviderAccount("owner-e2e", s.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	if !brain.CredentialsPresent || brain.State != "verified" {
		t.Fatalf("connected brain is not runnable: %#v", brain)
	}
	leasedHome, leased, release, leaseErr := LeaseSpecificBrain("owner-e2e", s.AccountID)
	if leaseErr != nil || leased == nil {
		t.Fatalf("pool could not lease the connected brain: %v", leaseErr)
	}
	defer release()
	if leasedHome != brainHome {
		t.Fatalf("lease used home %q, want the brain's own %q", leasedHome, brainHome)
	}
	if s.callbackPort == 0 {
		t.Fatal("the CLI listener port was not captured, so Cuan cannot bridge the browser")
	}
}
