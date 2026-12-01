package agent

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCommandCodeAuthLifecycleIsIdempotent(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	owner := "owner-lifecycle"
	first := StartCommandCodeAuth(owner)
	second := StartCommandCodeAuth(owner)
	if first.ID != second.ID || first.Status != "pending" {
		t.Fatalf("expected one resumable pending session: %#v %#v", first, second)
	}
	// No CLI sign-in exists in this brain's HOME, so the click must not be
	// reported as verified; the flow still closes the session.
	completed, err := CompleteCommandCodeAuth(first.ID, owner, true, true, "connected")
	if err != nil {
		t.Fatal(err)
	}
	if completed.Verified {
		t.Fatal("confirmation without a real CLI sign-in must not report verified")
	}
	third := StartCommandCodeAuth(owner)
	if third.ID == first.ID {
		t.Fatal("authenticated session must not be reused as pending")
	}
	if err := CancelCommandCodeAuth(third.ID, owner); err != nil {
		t.Fatal(err)
	}
	if err := CancelCommandCodeAuth(third.ID, owner); err != nil {
		t.Fatalf("cancel must be idempotent: %v", err)
	}
	got, err := GetCommandCodeAuth(third.ID, owner)
	if err != nil || got.Status != "cancelled" {
		t.Fatalf("expected cancelled session, got %#v %v", got, err)
	}
}

// Connecting CommandCode must produce a sign-in link. Two things used to break
// this: the login inherited CI= from the profile environment (present-but-empty
// counts as headless, so `commandcode login` printed nothing openable), and the
// URL reader raced the CLI. The login must run with a private environment and
// capture the complete link.
func TestCommandCodeAuthYieldsBrowserLink(t *testing.T) {
	if _, err := os.Stat("/opt/homebrew/bin/commandcode"); err != nil {
		if _, lookErr := commandCodeLookPath(); lookErr != nil {
			t.Skip("CommandCode CLI is not installed")
		}
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	// A CI variable in the parent environment must not leak into the login.
	t.Setenv("CI", "true")

	s := StartCommandCodeAuth("owner-link")
	if s.AccountID == "" {
		t.Fatalf("login did not bind a CommandCode brain: %#v", s)
	}
	if s.AuthURL == "" {
		t.Fatalf("connecting CommandCode produced no sign-in link: message=%q", s.Message)
	}
	if !commandCodeAuthURL.MatchString(s.AuthURL) {
		t.Fatalf("sign-in link is not the expected CommandCode URL: %q", s.AuthURL)
	}
	if s.callbackPort == 0 {
		t.Fatalf("sign-in link carried no callback port: %q", s.AuthURL)
	}

	// The brain is real and its HOME starts without an inherited sign-in.
	account, err := GetProviderAccount("owner-link", s.AccountID)
	if err != nil || account.Provider != commandCodeProvider {
		t.Fatalf("CommandCode brain was not created: %#v %v", account, err)
	}
	if IsCommandCodeLoggedInInDir(mustProviderHome(t, "owner-link", s.AccountID)) {
		t.Fatal("a fresh brain HOME must not start already signed in")
	}
	cancelLogin := CancelCommandCodeAuth(s.ID, "owner-link")
	if cancelLogin != nil {
		t.Fatal(cancelLogin)
	}
}

// The login environment isolates HOME but must never carry CI, which the CLI
// reads as headless and uses to skip the interactive browser flow.
func TestCommandCodeLoginEnvironmentOmitsCI(t *testing.T) {
	t.Setenv("CI", "true")
	home := t.TempDir()
	env := commandCodeLoginEnvironment(home)
	seenHome := false
	for _, item := range env {
		if item == "HOME="+home {
			seenHome = true
		}
		if len(item) >= 3 && item[:3] == "CI=" {
			t.Fatalf("login environment must not set CI: %v", env)
		}
	}
	if !seenHome {
		t.Fatalf("login environment does not isolate HOME: %v", env)
	}
}

// A login must not open a browser on the server: that browser lands on the CLI's
// own 127.0.0.1 callback and dead-ends ("can't connect to 127.0.0.1:<port>") while
// the human is on another machine. Both openers are shadowed on PATH.
func TestCommandCodeLoginEnvironmentNeutralizesBrowserOpeners(t *testing.T) {
	home := t.TempDir()
	loginEnv := commandCodeLoginEnvironment(home)
	var loginPath string
	for _, item := range loginEnv {
		if len(item) > 5 && item[:5] == "PATH=" {
			loginPath = item[5:]
		}
	}
	if loginPath == "" {
		t.Fatal("login environment has no PATH")
	}
	shimDir := filepath.SplitList(loginPath)[0]
	for _, name := range []string{"open", "xdg-open"} {
		file := filepath.Join(shimDir, name)
		fi, err := os.Stat(file)
		if err != nil || fi.Mode()&0111 == 0 {
			t.Fatalf("%s opener was not shadowed with an executable shim: %v", name, err)
		}
	}
}

func mustProviderHome(t *testing.T, owner, id string) string {
	t.Helper()
	home, err := ProviderAccountHome(owner, id)
	if err != nil {
		t.Fatal(err)
	}
	return home
}
