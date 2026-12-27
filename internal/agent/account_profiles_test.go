package agent

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestS26AccountPersistenceOwnerAndPaths(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	a, err := CreateProviderAccount("owner-a", "Google kerja")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := GetProviderAccount("owner-b", a.ID); err == nil {
		t.Fatal("another owner read account")
	}
	for _, id := range []string{"../outside", "acct_../../outside", "", "acct_bad"} {
		if _, err := ProviderAccountHome("owner-a", id); err == nil {
			t.Fatalf("unsafe id %q accepted", id)
		}
	}
	home, err := ProviderAccountHome("owner-a", a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if home == ConfigHome() {
		t.Fatal("profile uses service home")
	}
	if err := os.MkdirAll(AntigravityConfigDirPath(home), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(AntigravityCredentialsFilePath(home), []byte(`{"access_token":"fixture-only-not-a-real-token"}`), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := GetProviderAccount("owner-a", a.ID)
	if err != nil || !got.CredentialsPresent || got.Label != "Google kerja" {
		t.Fatalf("metadata roundtrip failed: %v", err)
	}
	expected := 1
	list, err := ListProviderAccounts("owner-a")
	if err != nil || len(list) != expected {
		t.Fatalf("list: %d %v (expected %d)", len(list), err, expected)
	}
	raw, _ := json.Marshal(got)
	if strings.Contains(string(raw), "owner-a") || strings.Contains(string(raw), home) || strings.Contains(string(raw), "fixture-only") {
		t.Fatal("private value leaked in DTO")
	}
	dir, _ := accountDirectory(a.ID)
	info, _ := os.Stat(filepath.Join(dir, "account.json"))
	if info.Mode().Perm() != 0600 {
		t.Fatal("metadata permissions")
	}
	other, _ := CreateProviderAccount("owner-a", "Google pribadi")
	otherHome, _ := ProviderAccountHome("owner-a", other.ID)
	if IsAntigravityLoggedInInDir(otherHome) {
		t.Fatal("empty profile inherited another account")
	}
	if _, err := StartProviderAccountAuth(context.Background(), "owner-a", a.ID); err == nil {
		t.Fatal("fresh login would overwrite existing credentials")
	}
}

// An account whose saved credential stopped working (unavailable /
// login_required) must be able to reconnect: the old blanket refusal made
// broken Antigravity accounts unrecoverable short of deleting the account.
// Verified and quota-limited credentials — healthy ones — stay protected.
func TestProviderAccountAuthAllowsReconnectOnlyWhenCredentialBroken(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	bin := t.TempDir()
	// Faithful to real agy: bare invocation only shows the interactive
	// login-method selector (and blocks); `login --no-browser` prints the
	// sign-in URL plus a paste-the-code prompt. A fixture that prints the
	// URL unconditionally hid the production timeout this rebuild fixes.
	script := "#!/bin/sh\n" +
		"if [ \"$1\" != \"login\" ] || [ \"$2\" != \"--no-browser\" ]; then\n" +
		"  printf 'Select login method:\\n > 1. Continue with Google\\n2. Use enterprise SSO\\n'\n" +
		"  read ignored\n" +
		"  exit 0\n" +
		"fi\n" +
		"printf 'Open this URL in a browser to sign in with Google:\\n\\n  https://accounts.google.com/o/oauth2/v2/auth?client_id=fixture&redirect_uri=http://localhost/fixture&response_type=code\\n\\nPaste the authorization code (or full callback URL) and press Enter:\\n'\n" +
		"read authcode\n" +
		"printf '{\"token\":{\"access_token\":\"fixture-reconnected-token\"}}' > \"$ANTIGRAVITY_TOKEN_PATH\"\n" +
		"sleep 2\n"
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))

	a, err := CreateProviderAccount("owner-reconnect", "Google pin5")
	if err != nil {
		t.Fatal(err)
	}
	home, err := ProviderAccountHome("owner-reconnect", a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(AntigravityConfigDirPath(home), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(AntigravityCredentialsFilePath(home), []byte(`{"access_token":"fixture-stale-token"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(AntigravityConfigDirPath(home), "cache"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(AntigravityConfigDirPath(home), "cache", "onboarding.json"), []byte(`{"onboardingComplete":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	setState := func(state string) {
		t.Helper()
		current, err := GetProviderAccount("owner-reconnect", a.ID)
		if err != nil {
			t.Fatal(err)
		}
		current.State = state
		if err := saveProviderAccount(current); err != nil {
			t.Fatal(err)
		}
	}

	// A quota-limited credential is healthy, just waiting: no overwrite.
	setState("quota_limited")
	if _, err := StartProviderAccountAuth(context.Background(), "owner-reconnect", a.ID); err == nil {
		t.Fatal("relogin allowed over a quota-limited (working) credential")
	}

	// An unavailable credential is precisely a reconnect.
	setState("unavailable")
	session, err := StartProviderAccountAuth(context.Background(), "owner-reconnect", a.ID)
	if err != nil {
		t.Fatalf("reconnect refused for broken credential: %v", err)
	}
	defer CancelAntigravityAuthSession(session.ID)
	if session.AuthURL == "" || !strings.Contains(session.AuthURL, "accounts.google.com") {
		t.Fatalf("reconnect session has no Google auth URL: %q", session.AuthURL)
	}
	if err := SubmitProviderAccountAuth("owner-reconnect", a.ID, session.ID, "fixture-code"); err != nil {
		t.Fatalf("reconnect code submit failed: %v", err)
	}
	raw, err := os.ReadFile(AntigravityCredentialsFilePath(home))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "fixture-reconnected-token") {
		t.Fatalf("credential was not replaced by reconnect sign-in: %s", raw)
	}
}

func TestS26ProfileEnvironmentDoesNotInheritSecrets(t *testing.T) {
	t.Setenv("GOOGLE_API_KEY", "secret-google")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "secret-aws")
	t.Setenv("ANTIGRAVITY_TOKEN_PATH", "/other/account")
	t.Setenv("HOME", "/original/service")
	t.Setenv("CI", "true")
	env := strings.Join(AntigravityProfileEnvironment("/isolated/profile"), "\n")
	for _, bad := range []string{"secret-google", "secret-aws", "/other/account", "HOME=/original/service", "CI="} {
		if strings.Contains(env, bad) {
			t.Fatalf("inherited %q", bad)
		}
	}
	if !strings.Contains(env, "HOME=/isolated/profile\n") || !strings.Contains(env, "XDG_CONFIG_HOME=/isolated/profile/.config") {
		t.Fatal("profile environment missing")
	}
	if os.Getenv("HOME") != "/original/service" {
		t.Fatal("global HOME changed")
	}
}

func TestAntigravityProfileEnvironmentPreservesPATHPrecedence(t *testing.T) {
	t.Setenv("PATH", "/opt/cuan/maintenance/go-build-gate:/usr/local/go/bin")
	entries := AntigravityProfileEnvironment("/isolated/profile")
	var gotPath string
	for _, entry := range entries {
		if strings.HasPrefix(entry, "PATH=") {
			gotPath = strings.TrimPrefix(entry, "PATH=")
			break
		}
	}
	want := "/isolated/profile/.local/bin:/opt/cuan/maintenance/go-build-gate:/usr/local/go/bin:/usr/local/bin:/opt/cuan/bin:/usr/bin:/bin"
	if gotPath != want {
		t.Fatalf("PATH precedence broken:\n got: %s\nwant: %s", gotPath, want)
	}
}

func TestS26ScopedOAuthRejectsOtherOwnerAccountAndLegacy(t *testing.T) {
	id := "s26-scoped-session"
	writer := &s25EnterWriter{done: make(chan struct{})}
	session := &AntigravityAuthSession{ID: id, OwnerID: "owner-a", AccountID: "acct-a", Stdin: writer, Done: make(chan struct{}), CreatedAt: time.Now()}
	authSessionsMu.Lock()
	authSessions[id] = session
	authSessionsMu.Unlock()
	defer CancelAntigravityAuthSession(id)
	if err := submitAntigravityAuthCode(id, "code", "owner-b", "acct-a"); err == nil {
		t.Fatal("other owner accepted")
	}
	if err := submitAntigravityAuthCode(id, "code", "owner-a", "acct-b"); err == nil {
		t.Fatal("other account accepted")
	}
	if err := SubmitAntigravityAuthCode(id, "code"); err == nil {
		t.Fatal("legacy endpoint accepted scoped session")
	}
	if CancelLegacyAntigravityAuthSession(id) {
		t.Fatal("legacy endpoint cancelled account session")
	}
	if err := CancelProviderAccountAuth("owner-b", "acct-a", id); err == nil {
		t.Fatal("other owner cancelled session")
	}
	if len(writer.input) != 0 {
		t.Fatal("untrusted code reached terminal")
	}
	if err := CancelProviderAccountAuth("owner-a", "acct-a", id); err != nil {
		t.Fatal(err)
	}
}

func TestS26RealIsolatedOAuthURL(t *testing.T) {
	if os.Getenv("CUAN_VERIFY_REAL_ACCOUNT_OAUTH") != "1" {
		t.Skip("explicit actual CLI check")
	}
	home := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	s, err := startAntigravityAuthSession(ctx, home, "real-check-owner", "real-check-account")
	if err != nil {
		t.Fatal(err)
	}
	defer CancelAntigravityAuthSession(s.ID)
	secondHome := t.TempDir()
	second, err := startAntigravityAuthSession(ctx, secondHome, "real-check-owner", "real-check-second-account")
	if err != nil {
		t.Fatal(err)
	}
	defer CancelAntigravityAuthSession(second.ID)
	if !validGoogleAuthURL(s.AuthURL) || !validGoogleAuthURL(second.AuthURL) || s.ID == second.ID || s.ProfileHome == second.ProfileHome {
		t.Fatal("isolated real profiles reused OAuth session")
	}
	parsed, _ := url.Parse(s.AuthURL)
	if !strings.Contains(parsed.Query().Get("prompt"), "select_account") {
		t.Fatal("new-account OAuth does not ask for account choice")
	}
	if IsAntigravityLoggedInInDir(home) || IsAntigravityLoggedInInDir(secondHome) {
		t.Fatal("fresh profile inherited credentials")
	}
	t.Log("Two actual isolated CLI profiles produced official Google OAuth URLs with distinct sessions; URL/session withheld. No consent/code submitted.")
}

func TestS26ScopedExpiryAndProfileCredentialTimestamp(t *testing.T) {
	home := t.TempDir()
	dir := AntigravityConfigDirPath(home)
	os.MkdirAll(dir, 0700)
	path := AntigravityCredentialsFilePath(home)
	os.WriteFile(path, []byte("fixture-credential-never-real"), 0600)
	before := time.Now().Add(-time.Hour)
	os.Chtimes(path, before, before)
	session := &AntigravityAuthSession{ID: "s26-expired", OwnerID: "owner", AccountID: "account", ProfileHome: home, CreatedAt: time.Now(), Done: make(chan struct{})}
	if sessionCredentialsSaved(session) {
		t.Fatal("old credential treated as new exchange")
	}
	now := time.Now()
	os.Chtimes(path, now, now)
	if !sessionCredentialsSaved(session) {
		t.Fatal("fresh profile credential not detected")
	}
	session.CreatedAt = time.Now().Add(-6 * time.Minute)
	authSessionsMu.Lock()
	authSessions[session.ID] = session
	authSessionsMu.Unlock()
	if submitAntigravityAuthCode(session.ID, "code", "owner", "account") == nil {
		t.Fatal("expired account OAuth accepted")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal("expiry deleted credential")
	}
}

func TestS26DedicatedProfileBinding(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	a, err := CreateProviderAccount("owner-a", "agent-one")
	if err != nil {
		t.Fatal(err)
	}
	home, _ := ProviderAccountHome("owner-a", a.ID)
	if err := BindProviderAccount("owner-a", a.ID, "agent-one", "conn_profile_first"); err == nil {
		t.Fatal("profile bound without login")
	}
	os.MkdirAll(AntigravityConfigDirPath(home), 0700)
	os.WriteFile(AntigravityCredentialsFilePath(home), []byte("fixture-only-credential-value"), 0600)
	if err := BindProviderAccount("owner-a", a.ID, "agent-one", "conn_profile_first"); err != nil {
		t.Fatal(err)
	}
	if err := BindProviderAccount("owner-a", a.ID, "agent-two", "conn_profile_second"); err == nil {
		t.Fatal("profile shared between agents")
	}
	if _, err := ProviderAccountForConnection("owner-b", "agent-one", "conn_profile_first"); err == nil {
		t.Fatal("other owner resolved binding")
	}
	if _, err := ProviderAccountForConnection("owner-a", "agent-two", "conn_profile_first"); err == nil {
		t.Fatal("other agent borrowed connection")
	}
	saved, err := ProviderAccountForConnection("owner-a", "agent-one", "conn_profile_first")
	if err != nil || saved.ID != a.ID {
		t.Fatal("persisted binding lost")
	}
	UnbindProviderAccount("owner-a", a.ID, "wrong-agent", "conn_profile_first")
	if _, err := ProviderAccountForConnection("owner-a", "agent-one", "conn_profile_first"); err != nil {
		t.Fatal("wrong rollback unbound another agent")
	}
	UnbindProviderAccount("owner-a", a.ID, "agent-one", "conn_profile_first")
	if _, err := ProviderAccountForConnection("owner-a", "agent-one", "conn_profile_first"); err == nil {
		t.Fatal("failed-registration binding survived rollback")
	}
	if !IsAntigravityLoggedInInDir(home) {
		t.Fatal("rollback removed login credential")
	}
}

func TestExtractAccountEmail(t *testing.T) {
	tempHome := t.TempDir()
	credDir := AntigravityConfigDirPath(tempHome)
	if err := os.MkdirAll(credDir, 0700); err != nil {
		t.Fatal(err)
	}

	// 1. JWT with email in payload
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256"}`))
	payload := base64.RawURLEncoding.EncodeToString([]byte(`{"email":"user@example.com","sub":"123"}`))
	tokenData, _ := json.Marshal(map[string]any{
		"id_token": header + "." + payload + ".signature",
	})
	if err := os.WriteFile(AntigravityCredentialsFilePath(tempHome), tokenData, 0600); err != nil {
		t.Fatal(err)
	}
	if got := extractAccountEmail(tempHome); got != "user@example.com" {
		t.Fatalf("expected user@example.com, got %q", got)
	}

	// 2. Direct email field
	directData, _ := json.Marshal(map[string]any{
		"email": "direct@example.com",
	})
	if err := os.WriteFile(AntigravityCredentialsFilePath(tempHome), directData, 0600); err != nil {
		t.Fatal(err)
	}
	if got := extractAccountEmail(tempHome); got != "direct@example.com" {
		t.Fatalf("expected direct@example.com, got %q", got)
	}
}
