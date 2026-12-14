package agent

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

func TestS25RejectCredentialInjection(t *testing.T) {
	if err := SubmitAntigravityAuthCode("missing", `{"token":"arbitrary-token-value"}`); err == nil {
		t.Fatal("credential JSON must not be accepted")
	}
	if err := SubmitAntigravityAuthCode("missing", "invalid-code"); err == nil {
		t.Fatal("unknown session must fail")
	}
	if err := SubmitAntigravityAuthCode("missing", "one\ntwo"); err == nil {
		t.Fatal("terminal input injection must fail")
	}
}

func TestS25ExpiredSession(t *testing.T) {
	id := "expired-test"
	authSessionsMu.Lock()
	authSessions[id] = &AntigravityAuthSession{ID: id, CreatedAt: time.Now().Add(-AntigravityAuthSessionLifetime - time.Minute)}
	authSessionsMu.Unlock()
	if err := SubmitAntigravityAuthCode(id, "code"); err == nil {
		t.Fatal("expired session accepted")
	}
}

func TestS25RealOAuthURL(t *testing.T) {
	if os.Getenv("CUAN_VERIFY_REAL_OAUTH") != "1" {
		t.Skip("explicit real CLI check only")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	session, err := StartAntigravityAuthSession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer CancelAntigravityAuthSession(session.ID)
	if !validGoogleAuthURL(session.AuthURL) {
		t.Fatal("official provider URL not found")
	}
	t.Log("Official Google OAuth URL captured from real interactive agy; URL and session withheld. Account owner must consent and provide authorization code.")
}

type s25EnterWriter struct {
	input []byte
	done  chan struct{}
}

func (w *s25EnterWriter) Write(input []byte) (int, error) {
	w.input = append(w.input, input...)
	close(w.done)
	return len(input), nil
}
func (w *s25EnterWriter) Close() error { return nil }

func TestS25AuthorizationCodeUsesTerminalEnter(t *testing.T) {
	id := "pty-enter-regression"
	done := make(chan struct{})
	writer := &s25EnterWriter{done: done}
	session := &AntigravityAuthSession{ID: id, CreatedAt: time.Now(), Done: done, Stdin: writer}
	authSessionsMu.Lock()
	authSessions[id] = session
	authSessionsMu.Unlock()
	defer CancelAntigravityAuthSession(id)
	_ = SubmitAntigravityAuthCode(id, "diagnostic-code")
	if string(writer.input) != "diagnostic-code\r" {
		t.Fatal("OAuth PTY must receive the Enter key, not a newline")
	}
}

func TestS25EligibilityRefusalReturnsCanonicalMessage(t *testing.T) {
	// The owner-facing regression: agy printed a multi-line eligibility dump
	// (with a verification URL) and the drawer showed it verbatim inside
	// "authorization failed (...); restart login". Eligibility must collapse
	// to the canonical message with no raw provider text and no restart cue.
	id := "eligibility-regression"
	done := make(chan struct{})
	close(done)
	session := &AntigravityAuthSession{
		ID: id, CreatedAt: time.Now(), Done: done, Failure: make(chan struct{}, 1),
		ProfileHome: t.TempDir(), credentialBaseline: map[string][32]byte{},
	}
	session.noteOutput("Error: Your current account is not eligible for Antigravity. Verify your account to continue.")
	session.noteOutput("Please verify your account in your browser to continue: https://accounts.google.com/v3/signin/continue?plt=secret-token-value")
	authSessionsMu.Lock()
	authSessions[id] = session
	authSessionsMu.Unlock()
	defer CancelAntigravityAuthSession(id)
	// Done is already closed, so submit reaches the ended-login guard before
	// the failure branches; assert the canonical mapping on the reason path
	// by reopening a live session shape instead.
	delete(authSessions, id)
	liveDone := make(chan struct{})
	session.Done = liveDone
	session.Stdin = &s25EnterWriter{done: make(chan struct{})}
	authSessionsMu.Lock()
	authSessions[id] = session
	authSessionsMu.Unlock()
	go func() {
		time.Sleep(50 * time.Millisecond)
		close(liveDone)
	}()
	err := SubmitAntigravityAuthCode(id, "diagnostic-code")
	if err == nil {
		t.Fatal("eligibility refusal must fail the submit")
	}
	if err.Error() != antigravityIneligibleMessage {
		t.Fatalf("eligibility submit error = %q, want canonical message", err.Error())
	}
	for _, leak := range []string{"restart login", "accounts.google.com", "secret-token-value", "authorization failed"} {
		if strings.Contains(err.Error(), leak) {
			t.Fatalf("canonical message leaks %q: %v", leak, err)
		}
	}
}

func TestS25ProbeErrorsDoNotExposeProviderOutput(t *testing.T) {
	for _, output := range []string{"AGY_ERROR RESOURCE_EXHAUSTED 429 quota secret-account-token", "unavailable secret-account-token"} {
		err := antigravityProbeError(output)
		if strings.Contains(err.Error(), "secret-account-token") {
			t.Fatal("raw provider output leaked")
		}
		if !strings.Contains(err.Error(), "Credentials are saved") {
			t.Fatal("missing factual credential state")
		}
	}
	if !strings.Contains(antigravityProbeError("quota 429").Error(), "quota") {
		t.Fatal("quota not classified")
	}
	// Eligibility refusals (observed verbatim from agy 1.5.30 against a valid
	// pin5 credential) must not collapse into the generic outage message:
	// reconnecting the same account can never fix account standing.
	eligibility := antigravityProbeError("error: Eligibility check failed: Your current account is not eligible for Antigravity. Verify your account to continue.")
	if !strings.Contains(eligibility.Error(), "not eligible") || !strings.Contains(eligibility.Error(), "Credentials are saved") {
		t.Fatalf("eligibility not classified distinctly: %v", eligibility)
	}
	if strings.Contains(eligibility.Error(), "provider outage") {
		t.Fatalf("eligibility misclassified as outage: %v", eligibility)
	}
}
