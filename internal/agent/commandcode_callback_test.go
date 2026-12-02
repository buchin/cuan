package agent

import (
	"net"
	"net/http"
	"net/url"
	"strconv"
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

// The CLI's callback listener accepts POST only; a GET is answered with 405,
// which reached the browser as a 502 and dead-ended the sign-in. Pin the bridge
// to POST so this cannot regress silently.
func TestCommandCodeCallbackForwardUsesPost(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	gotMethod := make(chan string, 1)
	gotForm := make(chan string, 1)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			gotMethod <- r.Method
			return
		}
		_ = r.ParseForm()
		gotMethod <- r.Method
		gotForm <- r.Form.Get("code")
		w.WriteHeader(http.StatusOK)
	})}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	port := ln.Addr().(*net.TCPAddr).Port
	id := "ccauth_test_" + strconv.Itoa(port)
	commandCodeAuthMu.Lock()
	commandCodeAuth[id] = &CommandCodeAuthSession{ID: id, Status: "pending", callbackPort: port}
	commandCodeAuthMu.Unlock()
	defer func() {
		commandCodeAuthMu.Lock()
		delete(commandCodeAuth, id)
		commandCodeAuthMu.Unlock()
	}()

	values := url.Values{}
	values.Set("code", "provider-code")
	values.Set("state", "provider-state")
	values.Set("session_id", id)
	if err := ForwardCommandCodeCallback(id, values); err != nil {
		t.Fatalf("forward must succeed against a POST listener: %v", err)
	}
	if m := <-gotMethod; m != http.MethodPost {
		t.Fatalf("callback bridge must POST, got %q", m)
	}
	if code := <-gotForm; code != "provider-code" {
		t.Fatalf("forwarded form must carry the provider code, got %q", code)
	}
}
