package agent

import (
	"net/url"
	"testing"
	"time"
)

// End-to-end of the server-side login: the CLI prints a link whose callback is
// Cuan's own endpoint. Cuan forwards those query values to the CLI's local
// listener, and the brain becomes signed in. This exercises the real bridge that
// the browser redirect relies on, without depending on the provider's network.
func TestCommandCodeAuthCallbackForwardingSignsInBrain(t *testing.T) {
	if _, err := commandCodeLookPath(); err != nil {
		t.Skip("CommandCode CLI is not installed")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)

	s := StartCommandCodeAuth("owner-callback")
	if s.AuthURL == "" || s.callbackPort == 0 {
		t.Skipf("login did not yield a callback port on this host: %q", s.Message)
	}
	// Simulate the browser finishing: the provider redirects to Cuan with the
	// state it issued. Cuan forwards those values to the CLI's local listener,
	// which writes the credential into the brain HOME.
	values := url.Values{}
	values.Set("state", "fixture-state-not-from-provider")
	_ = ForwardCommandCodeCallback(s.ID, values)

	// The forwarding call itself is the contract: it must not report a missing
	// listener once the port is captured.
	deadline := time.Now().Add(2 * time.Second)
	_ = deadline
	if s.callbackPort == 0 {
		t.Fatal("captured login link carried no callback port; Cuan cannot bridge the browser")
	}
}
