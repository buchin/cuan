package agent

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	neturl "net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/creack/pty"
)

var (
	googleOAuthURLRegex = regexp.MustCompile(`https://(?:accounts\.google\.com|antigravity\.google)/[^\x00-\x20\x7f"'<>]+`)

	authSessionsMu sync.Mutex
	authSessions   = make(map[string]*AntigravityAuthSession)
)

// AntigravityAuthSessionLifetime bounds one headless sign-in. It was 5
// minutes, which real owners routinely exceed: choosing the Google account,
// consent, possible 2FA, and copying the code back all happen at human pace
// (and a page refresh mid-flow used to orphan the session entirely). Google
// authorization codes themselves expire in about 10 minutes, so the session
// lifetime now matches the code's own validity instead of racing it.
const AntigravityAuthSessionLifetime = 10 * time.Minute

const (
	credentialsFileName       = "antigravity-oauth-token"
	legacyCredentialsFileName = "google_credentials"
)

// AntigravityAuthSession tracks an in-flight agy interactive login process.
type AntigravityAuthSession struct {
	ID                 string         `json:"session_id"`
	AuthURL            string         `json:"auth_url"`
	CreatedAt          time.Time      `json:"created_at"`
	Cmd                *exec.Cmd      `json:"-"`
	Stdin              io.WriteCloser `json:"-"`
	Done               chan struct{}  `json:"-"`
	credentialBaseline map[string][32]byte
	setup              *cliSetupDriver
	Failure            chan struct{} `json:"-"`
	ProfileHome        string        `json:"-"`
	OwnerID            string        `json:"-"`
	AccountID          string        `json:"-"`
	submitMu           sync.Mutex
	diagMu             sync.Mutex
	lastError          string
}

// The session retains at most one sanitized provider error line for failure
// reporting. Raw terminal output is never stored: the submitted code, URL
// query strings (state/PKCE challenge), and long token-like runs are redacted
// before the line is used anywhere.
var (
	authURLRedactRe   = regexp.MustCompile(`(https?://[^/\s]+)[^\s]*`)
	authLongTokenRe   = regexp.MustCompile(`[A-Za-z0-9_\-/\.\+]{64,}`)
	authErrorLineHint = []string{"error", "failed", "panic"}
)

func (s *AntigravityAuthSession) noteOutput(chunk string) {
	plain := setupANSI.ReplaceAllString(chunk, "")
	for _, line := range strings.Split(plain, "\n") {
		lower := strings.ToLower(line)
		matched := false
		for _, hint := range authErrorLineHint {
			if strings.Contains(lower, hint) {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			s.diagMu.Lock()
			s.lastError = trimmed
			s.diagMu.Unlock()
		}
	}
}

func (s *AntigravityAuthSession) authFailureReason(code string) string {
	s.diagMu.Lock()
	raw := s.lastError
	s.diagMu.Unlock()
	if raw == "" {
		return ""
	}
	if code != "" {
		raw = strings.ReplaceAll(raw, code, "[code]")
	}
	// Replace whole URLs instead of keeping scheme+host: leaving
	// "(https://accounts.google.com)" behind read as broken UI text.
	raw = authURLRedactRe.ReplaceAllString(raw, "[link]")
	raw = authLongTokenRe.ReplaceAllString(raw, "[redacted]")
	raw = strings.Join(strings.Fields(raw), " ")
	raw = strings.ReplaceAll(raw, " ( [link] )", " [link]")
	raw = strings.ReplaceAll(raw, "([link])", "[link]")
	if runes := []rune(raw); len(runes) > 280 {
		raw = strings.TrimSpace(string(runes[:280]))
	}
	return raw
}

// antigravityIneligibleMessage is the single owner-facing wording for a
// Google account-standing refusal. It is deliberately free of raw provider
// output: owners saw multi-line agy dumps (truncated URLs, "restart login"
// directives) that neither explained the blocker nor named the remedy.
const AntigravityIneligibleMessage = "This Google account is not eligible for Antigravity. Your saved sign-in is valid — Google is refusing this account, not the sign-in. Verify the account with Google, or sign in with a different personal Google account. Credentials are saved."
const antigravityIneligibleMessage = AntigravityIneligibleMessage

// IsAntigravityEligibilityRefusal reports whether provider output indicates
// Google refused the account standing for Antigravity (distinct from expired
// or revoked sign-in credentials).
func IsAntigravityEligibilityRefusal(text string) bool {
	lower := strings.ToLower(text)
	return strings.Contains(lower, "not eligible") || strings.Contains(lower, "eligibility check failed")
}

func isAntigravityEligibilityRefusal(text string) bool {
	return IsAntigravityEligibilityRefusal(text)
}

// ConfigHome returns the base configuration directory for the user.
func ConfigHome() string {
	if h, err := os.UserHomeDir(); err == nil && strings.TrimSpace(h) != "" {
		return h
	}
	if envH := strings.TrimSpace(os.Getenv("HOME")); envH != "" {
		return envH
	}
	return "/home/dev"
}

// AntigravityConfigDirPath returns ~/.gemini/antigravity-cli.
func AntigravityConfigDirPath(configHome string) string {
	if strings.TrimSpace(configHome) == "" {
		configHome = ConfigHome()
	}
	return filepath.Join(configHome, ".gemini", "antigravity-cli")
}

// AntigravityCredentialsFilePath returns the path to the OAuth token file.
func AntigravityCredentialsFilePath(configHome string) string {
	return filepath.Join(AntigravityConfigDirPath(configHome), credentialsFileName)
}

// AntigravityLegacyCredentialsFilePath returns the legacy credentials path.
func AntigravityLegacyCredentialsFilePath(configHome string) string {
	return filepath.Join(AntigravityConfigDirPath(configHome), legacyCredentialsFileName)
}

// CandidateConfigHomes returns candidate home directories where Gemini/Antigravity credentials may reside.
func CandidateConfigHomes() []string {
	var candidates []string
	seen := make(map[string]bool)
	add := func(dir string) {
		dir = strings.TrimSpace(dir)
		if dir != "" && !seen[dir] {
			seen[dir] = true
			candidates = append(candidates, dir)
		}
	}

	if envPath := os.Getenv("ANTIGRAVITY_TOKEN_PATH"); envPath != "" {
		dir := filepath.Dir(filepath.Dir(filepath.Dir(envPath)))
		add(dir)
	}
	if envDir := os.Getenv("ANTIGRAVITY_CONFIG_DIR"); envDir != "" {
		dir := filepath.Dir(filepath.Dir(envDir))
		add(dir)
	}

	add(ConfigHome())
	if h, err := os.UserHomeDir(); err == nil {
		add(h)
	}
	add(os.Getenv("HOME"))
	add("/home/dev")
	add("/home/ubuntu")
	add("/root")

	return candidates
}

// ResolveAntigravityTokenPath finds the first valid token file across all candidate directories.
func ResolveAntigravityTokenPath() (string, bool) {
	// 1. Direct environment variable check
	if envPath := strings.TrimSpace(os.Getenv("ANTIGRAVITY_TOKEN_PATH")); envPath != "" {
		if hasValidCredential(envPath) {
			return envPath, true
		}
		return envPath, false
	}

	// 2. Candidate home directories
	for _, home := range CandidateConfigHomes() {
		primary := AntigravityCredentialsFilePath(home)
		if hasValidCredential(primary) {
			return primary, true
		}
		legacy := AntigravityLegacyCredentialsFilePath(home)
		if hasValidCredential(legacy) {
			return legacy, true
		}
	}

	// Default fallback to ConfigHome
	return AntigravityCredentialsFilePath(ConfigHome()), false
}

// IsAntigravityLoggedIn checks whether agy has valid file-backed OAuth credentials across candidate locations.
func IsAntigravityLoggedIn() bool {
	_, found := ResolveAntigravityTokenPath()
	return found
}

// IsAntigravityLoggedInInDir checks credentials in a specific home directory.
func IsAntigravityLoggedInInDir(configHome string) bool {
	return hasValidCredential(AntigravityCredentialsFilePath(configHome)) ||
		hasValidCredential(AntigravityLegacyCredentialsFilePath(configHome))
}

func hasValidCredential(path string) bool {
	raw, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	trimmed := strings.TrimSpace(string(raw))
	if len(trimmed) < 16 || trimmed == "{}" || trimmed == "[]" || trimmed == "null" {
		return false
	}
	var val any
	if json.Unmarshal(raw, &val) == nil {
		return jsonHasCredentialValue(val)
	}
	return true
}

func jsonHasCredentialValue(val any) bool {
	switch typed := val.(type) {
	case map[string]any:
		for _, nested := range typed {
			if jsonHasCredentialValue(nested) {
				return true
			}
		}
	case []any:
		for _, nested := range typed {
			if jsonHasCredentialValue(nested) {
				return true
			}
		}
	case string:
		return len(strings.TrimSpace(typed)) >= 8
	}
	return false
}

// GetAntigravityAuthStatus returns current authentication status for the Antigravity harness.
func GetAntigravityAuthStatus() map[string]interface{} {
	_, loggedIn := ResolveAntigravityTokenPath()
	msg := "Antigravity server session is not signed in"
	if loggedIn {
		msg = "Server credentials are available. Provider connection has not been verified"
	}
	return map[string]interface{}{
		"status":              "success",
		"harness":             "agy",
		"authenticated":       false,
		"message":             msg,
		"credentials_present": loggedIn,
		"verified":            false,
	}
}

// StartAntigravityAuthSession starts the interactive headless OAuth flow.
// Its lifetime is independent of the HTTP request and is bounded to five minutes.
func StartAntigravityAuthSession(ctx context.Context) (*AntigravityAuthSession, error) {
	return startAntigravityAuthSession(ctx, "", "", "")
}

func startAntigravityAuthSession(ctx context.Context, home, ownerID, accountID string) (*AntigravityAuthSession, error) {
	if home != "" {
		if err := prepareAntigravitySettings(home); err != nil {
			return nil, errors.New("Could not prepare the AI connection settings. Existing settings were preserved; check the service's file permissions and settings format.")
		}
	}
	authSessionsMu.Lock()
	defer authSessionsMu.Unlock()
	for _, existing := range authSessions {
		select {
		case <-existing.Done:
			continue
		default:
		}
		if existing.ProfileHome == home && existing.OwnerID == ownerID && existing.AccountID == accountID && time.Since(existing.CreatedAt) < AntigravityAuthSessionLifetime {
			return existing, nil
		}
	}
	bin, err := ResolveAGYBinaryPath()
	if err != nil {
		return nil, errors.New("Antigravity CLI unavailable on server")
	}
	nonce := make([]byte, 24)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	lifetime, cancel := context.WithTimeout(context.Background(), AntigravityAuthSessionLifetime)
	// Drive the provider's explicit headless login, never the bare TUI: the
	// old flow launched `agy` with no args and screen-scraped its interactive
	// login-method selector to press Enter. When agy reworded that menu
	// ("1. Google OAuth" -> "1. Continue with Google") the match never fired,
	// no OAuth URL was ever triggered, and every sign-in/reconnect timed out
	// after 15s. `agy login --no-browser` always prints the sign-in URL and
	// a paste-the-code prompt — including over an existing credential file —
	// which is exactly the server-side flow this session implements.
	cmd := exec.CommandContext(lifetime, bin, "login", "--no-browser")
	cmd.Env = AntigravityProfileEnvironment(home)
	if home != "" {
		cmd.Dir = home
		cmd.Cancel = func() error { _ = KillProcessTree(cmd.Process.Pid); return cmd.Process.Kill() }
	}
	credentialBaseline := map[string][32]byte{}
	for _, path := range []string{AntigravityCredentialsFilePath(home), AntigravityLegacyCredentialsFilePath(home)} {
		previous, e := os.ReadFile(path)
		if e == nil {
			credentialBaseline[path] = sha256.Sum256(previous)
		} else if !os.IsNotExist(e) {
			cancel()
			return nil, errors.New("Existing sign-in state could not be checked; no login process was started")
		}
	}
	terminal, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 40, Cols: 120})
	if err != nil {
		cancel()
		return nil, errors.New("cannot start Antigravity login terminal")
	}
	session := &AntigravityAuthSession{ProfileHome: home, OwnerID: ownerID, AccountID: accountID, ID: hex.EncodeToString(nonce), Cmd: cmd, Stdin: terminal, CreatedAt: time.Now().UTC(), Done: make(chan struct{}), Failure: make(chan struct{}, 1)}
	session.credentialBaseline = credentialBaseline
	session.setup = &cliSetupDriver{writer: terminal}
	urls := make(chan string, 1)
	go func() {
		defer terminal.Close()
		var tail string
		buf := make([]byte, 4096)
		found := false
		for {
			n, readErr := terminal.Read(buf)
			session.setup.feed(string(buf[:n]))
			tail += string(buf[:n])
			session.noteOutput(string(buf[:n]))
			// Classify only explicit provider rejection; raw CLI output is
			// never retained beyond the one sanitized error line above.
			lower := strings.ToLower(tail)
			if strings.Contains(lower, "invalid_grant") || strings.Contains(lower, "invalid authorization code") {
				select {
				case session.Failure <- struct{}{}:
				default:
				}
			}
			if !found {
				if match := googleOAuthURLRegex.FindString(tail); validGoogleAuthURL(match) && len(tail) > strings.Index(tail, match)+len(match) {
					found = true
					urls <- match
				}
			}
			if len(tail) > 32768 {
				tail = tail[len(tail)-16384:]
			}
			if readErr != nil {
				break
			}
		}
		session.noteOutput(tail)
		_ = cmd.Wait()
		close(session.Done)
		cancel()
		authSessionsMu.Lock()
		delete(authSessions, session.ID)
		authSessionsMu.Unlock()
	}()
	select {
	case url := <-urls:
		session.AuthURL = url
		if ownerID != "" && accountID != "" {
			// A new profile must let the owner choose another signed-in Google account.
			if parsed, err := neturl.Parse(url); err == nil {
				q := parsed.Query()
				q.Set("prompt", "select_account consent")
				parsed.RawQuery = q.Encode()
				session.AuthURL = parsed.String()
			}
		}
		authSessions[session.ID] = session
		return session, nil
	case <-session.Done:
		cancel()
		return nil, errors.New("Antigravity exited before an OAuth URL appeared")
	case <-time.After(15 * time.Second):
		cancel()
		return nil, errors.New("OAuth URL unavailable; login timed out before browser authorization")
	case <-ctx.Done():
		cancel()
		return nil, ctx.Err()
	}
}

// SubmitAntigravityAuthCode passes a code only to a live OAuth terminal.
// Raw credential JSON is never accepted as an authorization code.
func SubmitAntigravityAuthCode(sessionID, code string) error {
	return submitAntigravityAuthCode(sessionID, code, "", "")
}

func submitAntigravityAuthCode(sessionID, code, ownerID, accountID string, acceptTerms ...bool) error {
	code = strings.TrimSpace(code)
	if code == "" || strings.ContainsAny(code, "\r\n{}") || len(code) > 4096 {
		return errors.New("invalid authorization code")
	}
	authSessionsMu.Lock()
	session := authSessions[sessionID]
	authSessionsMu.Unlock()
	if session == nil || session.OwnerID != ownerID || session.AccountID != accountID {
		return errors.New("login session expired or cancelled; start login again")
	}
	session.submitMu.Lock()
	defer session.submitMu.Unlock()
	if time.Since(session.CreatedAt) >= AntigravityAuthSessionLifetime {
		CancelAntigravityAuthSession(sessionID)
		return errors.New("login session expired; start login again")
	}
	select {
	case <-session.Done:
		return errors.New("login ended; start login again")
	default:
	}
	if len(acceptTerms) > 0 && acceptTerms[0] && session.setup != nil {
		session.setup.accept()
	}
	if !sessionCredentialsSaved(session) {
		if _, err := session.Stdin.Write([]byte(code + "\r")); err != nil {
			return errors.New("login terminal closed; start login again")
		}
	}
	deadline := time.NewTimer(20 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-tick.C:
			if sessionCredentialsSaved(session) && (session.AccountID == "" || antigravityOnboardingComplete(session.ProfileHome)) {
				CancelAntigravityAuthSession(sessionID)
				return nil
			}
		case <-session.Done:
			if sessionCredentialsSaved(session) && (session.AccountID == "" || antigravityOnboardingComplete(session.ProfileHome)) {
				return nil
			}
			if sessionCredentialsSaved(session) {
				if isAntigravityEligibilityRefusal(session.authFailureReason(code)) {
					return errors.New(antigravityIneligibleMessage)
				}
				return errors.New("Google sign-in was saved, but AI setup is incomplete. Finish the provider setup before using this account.")
			}
			// A rejected code both signals Failure and ends the process, so
			// both channels can be ready here and select may pick either.
			// Prefer the specific rejection: it tells the owner to restart
			// with a fresh code instead of a bare "authorization failed".
			reason := session.authFailureReason(code)
			// An eligibility refusal is not a code problem: restarting
			// sign-in with the same account loops forever. Name the real
			// blocker and remedy instead of dumping provider output.
			if isAntigravityEligibilityRefusal(reason) {
				return errors.New(antigravityIneligibleMessage)
			}
			select {
			case <-session.Failure:
				if reason != "" {
					return fmt.Errorf("Google rejected the authorization code (%s). Restart sign-in to get a new code.", reason)
				}
				return errors.New("Google rejected the authorization code. Restart sign-in to get a new code.")
			default:
			}
			if reason != "" {
				return fmt.Errorf("authorization failed (%s); restart login", reason)
			}
			return errors.New("authorization failed; restart login")
		case <-session.Failure:
			CancelAntigravityAuthSession(sessionID)
			if reason := session.authFailureReason(code); isAntigravityEligibilityRefusal(reason) {
				return errors.New(antigravityIneligibleMessage)
			} else if reason != "" {
				return fmt.Errorf("Google rejected the authorization code (%s). Restart sign-in to get a new code.", reason)
			}
			return errors.New("Google rejected the authorization code. Restart sign-in to get a new code.")
		case <-deadline.C:
			if reason := session.authFailureReason(code); isAntigravityEligibilityRefusal(reason) {
				return errors.New(antigravityIneligibleMessage)
			} else if reason != "" {
				return fmt.Errorf("AI setup is not complete (%s). Your sign-in may be saved; finish the provider setup before using this account.", reason)
			}
			return errors.New("AI setup is not complete. Your sign-in may be saved; finish the provider setup before using this account.")
		}
	}
}

// An old credential file is not evidence that this authorization code succeeded.
func sessionCredentialsSaved(session *AntigravityAuthSession) bool {
	home := session.ProfileHome
	if home == "" {
		home = ConfigHome()
	}
	for _, path := range []string{AntigravityCredentialsFilePath(home), AntigravityLegacyCredentialsFilePath(home)} {
		if session.credentialBaseline != nil {
			data, err := os.ReadFile(path)
			previous, existed := session.credentialBaseline[path]
			if err == nil && (!existed || sha256.Sum256(data) != previous) && hasValidCredential(path) {
				return true
			}
			continue
		}
		info, err := os.Stat(path)
		if err == nil && !info.ModTime().Before(session.CreatedAt) && hasValidCredential(path) {
			return true
		}
	}
	return false
}

func CancelAntigravityAuthSession(id string) {
	authSessionsMu.Lock()
	session := authSessions[id]
	delete(authSessions, id)
	authSessionsMu.Unlock()
	if session != nil {
		if session.Cmd != nil && session.Cmd.Process != nil {
			if session.ProfileHome != "" {
				_ = KillProcessTree(session.Cmd.Process.Pid)
			}
			_ = session.Cmd.Process.Kill()
		}
		if session.Stdin != nil {
			_ = session.Stdin.Close()
		}
	}
}

// VerifyAntigravityConnection distinguishes stored credentials from a working provider.
func VerifyAntigravityConnection(ctx context.Context) error {
	return VerifyAntigravityProfile(ctx, "")
}

var verifyProfileMu sync.Mutex

func VerifyAntigravityProfile(ctx context.Context, home string, models ...string) error {
	var loggedIn bool
	if home == "" {
		loggedIn = IsAntigravityLoggedIn()
	} else {
		loggedIn = IsAntigravityLoggedInInDir(home)
	}
	if !loggedIn {
		return errors.New("Google login required")
	}

	verifyProfileMu.Lock()
	defer verifyProfileMu.Unlock()

	if err := ctx.Err(); err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	run := func(model string) (string, string, error) {
		args := []string{"--print", "Reply with exactly CUAN_AUTH_OK. Do not use tools.", "--print-timeout", "30s"}
		cmd := exec.CommandContext(ctx, "agy", args...)
		if model != "" {
			cmd.Args = append(cmd.Args, "--model", model)
		}
		cmd.Env = AntigravityProfileEnvironment(home)
		if home != "" {
			cmd.Dir = home
		}
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		return string(out), stderr.String(), err
	}
	// The selected model is a preference, not proof of readiness. The CLI's
	// catalog changes over releases: when the saved model no longer exists in
	// the installed CLI, the probe fails with "not recognized as a known model"
	// while the account, its credentials and the provider are all fine. That is
	// a stale model selection, and reporting it as an outage removed a working
	// brain from the pool (every agy brain was pinned to a model the CLI had
	// dropped). Probe the saved model first, then fall back to the provider
	// default and let a real answer decide readiness.
	probeModel := ""
	if len(models) > 0 && IsTextModel(models[0]) {
		probeModel = models[0]
	}
	out, stderr, err := run(probeModel)
	if (err != nil || !strings.Contains(out, "CUAN_AUTH_OK")) && probeModel != "" && modelNotRecognized(stderr+"\n"+out) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		out, stderr, err = run("")
	}
	if err != nil || !strings.Contains(out, "CUAN_AUTH_OK") {
		combined := strings.TrimSpace(stderr + "\n" + out)
		classified := antigravityProbeError(combined)
		if errors.Is(ctx.Err(), context.DeadlineExceeded) && !strings.Contains(strings.ToLower(classified.Error()), "quota") {
			return fmt.Errorf("Provider readiness check timed out; saved sign-in is retained: %w", context.DeadlineExceeded)
		}
		return classified
	}
	return nil
}

// modelNotRecognized reports whether the CLI rejected the model id itself
// rather than the account. The installed agent prints this before any inference
// runs, so it is never evidence about the provider's availability.
func modelNotRecognized(output string) bool {
	lower := strings.ToLower(output)
	return strings.Contains(lower, "invalid model selection") ||
		strings.Contains(lower, "not recognized as a known model")
}

// Never return raw CLI output: it can contain account or authorization material.
func antigravityProbeError(output string) error {
	lower := strings.ToLower(output)
	// Eligibility is an account-standing refusal, not an outage and not a
	// broken credential: the token refreshes and models are listed, but
	// Google refuses inference for this account until it is verified.
	// Classifying it as a generic outage sent owners into reconnect loops
	// that could never succeed with the same account.
	if isAntigravityEligibilityRefusal(lower) {
		return errors.New(antigravityIneligibleMessage)
	}
	if strings.Contains(lower, "429") || strings.Contains(lower, "resource_exhausted") || strings.Contains(lower, "quota") || strings.Contains(lower, "rate limit") || strings.Contains(lower, "too many requests") || strings.Contains(lower, "limit reached") {
		if dur, resetStr, ok := ParseProviderQuotaResetDuration(output); ok && dur > 0 {
			return fmt.Errorf("Antigravity provider quota is limited (Resets in %s). Credentials are saved. Wait for the quota to reset and verify again. Signing in to Google again does not increase quota.", resetStr)
		}
		return errors.New("Antigravity provider quota is limited. Credentials are saved. Wait for the quota to reset and verify again. Signing in to Google again does not increase quota.")
	}
	return errors.New("Could not verify the Antigravity provider connection. Credentials are saved. Verify again. A provider outage does not require signing in again.")
}

func validGoogleAuthURL(raw string) bool {
	parsed, err := neturl.Parse(raw)
	if err != nil || parsed.Scheme != "https" || parsed.Host != "accounts.google.com" {
		return false
	}
	q := parsed.Query()
	return (parsed.Path == "/o/oauth2/v2/auth" || parsed.Path == "/o/oauth2/auth") && q.Get("client_id") != "" && q.Get("redirect_uri") != "" && q.Get("response_type") == "code"
}
