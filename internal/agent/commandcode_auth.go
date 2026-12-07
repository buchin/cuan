package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/creack/pty"
)

type CommandCodeAuthSession struct {
	ID            string    `json:"id"`
	OwnerID       string    `json:"-"`
	AccountID     string    `json:"account_id,omitempty"`
	Status        string    `json:"status"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
	ExpiresAt     time.Time `json:"expires_at"`
	Authenticated bool      `json:"authenticated"`
	Verified      bool      `json:"verified"`
	Message       string    `json:"message,omitempty"`
	AuthURL       string    `json:"auth_url,omitempty"`
	cmd           *exec.Cmd
	terminal      *os.File
	callbackPort  int
	home          string
}

var commandCodeAuthMu sync.Mutex
var commandCodeAuth = map[string]*CommandCodeAuthSession{}

func commandCodeAuthPath() string {
	return filepath.Join(ConfigHome(), ".local", "share", "cuan", "commandcode-auth.json")
}
func loadCommandCodeAuthLocked() {
	if len(commandCodeAuth) > 0 {
		return
	}
	b, e := os.ReadFile(commandCodeAuthPath())
	if e != nil {
		return
	}
	var all map[string]*CommandCodeAuthSession
	if json.Unmarshal(b, &all) == nil {
		commandCodeAuth = all
	}
}
func persistCommandCodeAuthLocked() {
	p := commandCodeAuthPath()
	_ = os.MkdirAll(filepath.Dir(p), 0700)
	b, _ := json.Marshal(commandCodeAuth)
	tmp := p + ".tmp"
	if os.WriteFile(tmp, b, 0600) == nil {
		_ = os.Rename(tmp, p)
	}
}

// StartCommandCodeAuth begins the interactive CLI sign-in for the owner's
// CommandCode brain. The CLI resolves its sign-in from HOME only, so the login
// runs inside that brain's own account HOME: a login sharing the service's HOME
// found an already-authenticated session, printed "Authenticated" and exited
// without ever emitting a browser URL, which is why connecting CommandCode
// appeared to do nothing. A private HOME always starts unauthenticated, so the
// CLI reliably prints the sign-in link.
func StartCommandCodeAuth(owner string) *CommandCodeAuthSession {
	owner = strings.TrimSpace(owner)
	account, accErr := EnsureCommandCodeAccount(owner, "", "")
	home := ""
	accountID := ""
	if accErr == nil && account != nil {
		accountID = account.ID
		if h, err := ProviderAccountHome(owner, account.ID); err == nil {
			home = h
		}
	}

	commandCodeAuthMu.Lock()
	loadCommandCodeAuthLocked()
	now := time.Now().UTC()
	for _, s := range commandCodeAuth {
		if s.OwnerID == owner && s.Status == "pending" && now.Before(s.ExpiresAt) {
			// A retry must reuse the same brain and its in-flight login instead of
			// spawning a second CLI against a fresh HOME.
			c := *s
			commandCodeAuthMu.Unlock()
			return &c
		}
	}
	id := generateHexID("ccauth")
	s := &CommandCodeAuthSession{ID: id, OwnerID: owner, AccountID: accountID, Status: "pending", CreatedAt: now, UpdatedAt: now, ExpiresAt: now.Add(5 * time.Minute), Message: "Complete CommandCode sign-in in your browser.", home: home}
	commandCodeAuth[id] = s
	persistCommandCodeAuthLocked()
	commandCodeAuthMu.Unlock()

	if home == "" {
		s.Message = fmt.Sprintf("Could not prepare the CommandCode brain: %v", accErr)
		return sCopy(s)
	}

	// CommandCode's official login flow requires a TTY. Start it server-side and
	// expose the resulting browser URL to the Cuan UI.
	cmd := exec.Command("commandcode", "login")
	cmd.Env = commandCodeLoginEnvironment(home)
	term, err := pty.Start(cmd)
	if err != nil {
		commandCodeAuthMu.Lock()
		s.Message = fmt.Sprintf("Could not start CommandCode login: %v", err)
		persistCommandCodeAuthLocked()
		commandCodeAuthMu.Unlock()
		return sCopy(s)
	}
	s.cmd, s.terminal = cmd, term
	go readCommandCodeLogin(s)
	// Wait until the CLI prints the sign-in link or the login cannot start. The
	// browser flow does a network auth-status check first, so a fixed 2s window
	// raced it and handed an empty URL back to the UI.
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		commandCodeAuthMu.Lock()
		ready := s.AuthURL != "" || strings.HasPrefix(s.Message, "Could not")
		commandCodeAuthMu.Unlock()
		if ready {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	commandCodeAuthMu.Lock()
	if s.AuthURL == "" && !strings.HasPrefix(s.Message, "Could not") {
		s.Message = "The CommandCode CLI did not offer a sign-in link. Check the server can run commandcode login, then try again."
	}
	persistCommandCodeAuthLocked()
	c := *s
	commandCodeAuthMu.Unlock()
	return &c
}

// sCopy returns a copy for callers that must not observe later mutations.
func sCopy(s *CommandCodeAuthSession) *CommandCodeAuthSession {
	c := *s
	return &c
}

// The CLI wraps links in OSC-8 hyperlinks terminated by BEL and also prints a
// truncated duplicate. Requiring the query through `mode=redirect` means only a
// fully-written URL matches: a chunk read that stopped mid-URL (e.g. right after
// `?callback=`) and the truncated copy are both ignored until the real link is
// complete.
var commandCodeAuthURL = regexp.MustCompile(`https://commandcode\.ai/studio/auth/cli\?[!-~]*?mode=redirect`)
var commandCodeCallback = regexp.MustCompile(`callback=http%3A%2F%2F(?:127\.0\.0\.1|localhost)%3A([0-9]+)%2Fcallback`)

// isDone reports whether the login has reached a terminal state, so the PTY
// reader can stop draining once the sign-in is finished.
func (s *CommandCodeAuthSession) isDone() bool {
	commandCodeAuthMu.Lock()
	defer commandCodeAuthMu.Unlock()
	switch s.Status {
	case "authenticated", "cancelled", "expired":
		return true
	}
	return false
}

func readCommandCodeLogin(s *CommandCodeAuthSession) {
	if s.terminal == nil {
		return
	}
	buf := make([]byte, 4096)
	var output strings.Builder
	// Keep draining the PTY for the whole login, not just until the link is seen:
	// the CLI's TUI repaints continuously, and if nothing reads its output the PTY
	// buffer fills and the process blocks on write — it then never consumes the
	// API key a hosted Cuan pastes in, so the sign-in silently stalls.
	deadline := time.NewTimer(5 * time.Minute)
	defer deadline.Stop()
	gotURL := false
	for {
		select {
		case <-deadline.C:
			return
		default:
		}
		n, err := s.terminal.Read(buf)
		if n > 0 {
			// Keep only a tail so the builder cannot grow unbounded over a long login.
			output.Write(buf[:n])
			if output.Len() > 64*1024 {
				trimmed := output.String()
				output.Reset()
				output.WriteString(trimmed[len(trimmed)-16*1024:])
			}
		}
		if !gotURL {
			if m := commandCodeAuthURL.FindString(output.String()); m != "" {
				gotURL = true
				commandCodeAuthMu.Lock()
				s.AuthURL = m
				if p := commandCodeCallback.FindStringSubmatch(m); len(p) == 2 {
					if port, convErr := strconv.Atoi(p[1]); convErr == nil {
						s.callbackPort = port
					}
				}
				s.Message = "Open the CommandCode sign-in link to continue."
				s.UpdatedAt = time.Now().UTC()
				persistCommandCodeAuthLocked()
				commandCodeAuthMu.Unlock()
			}
		}
		if err != nil || n <= 0 {
			return
		}
		if gotURL && s.isDone() {
			return
		}
	}
}
func detachCommandCodeLoginProcessLocked(s *CommandCodeAuthSession) (*exec.Cmd, *os.File) {
	if s == nil {
		return nil, nil
	}
	cmd, term := s.cmd, s.terminal
	s.cmd, s.terminal = nil, nil
	return cmd, term
}

func stopCommandCodeLoginProcess(cmd *exec.Cmd, term *os.File) {
	if term != nil {
		_ = term.Close()
	}
	if cmd != nil {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	}
}

func GetCommandCodeAuth(id, owner string) (*CommandCodeAuthSession, error) {
	commandCodeAuthMu.Lock()
	loadCommandCodeAuthLocked()
	s := commandCodeAuth[id]
	if s == nil || s.OwnerID != owner {
		commandCodeAuthMu.Unlock()
		return nil, errors.New("Sign-in session is unavailable")
	}
	var stopCmd *exec.Cmd
	var stopTerm *os.File
	if time.Now().UTC().After(s.ExpiresAt) && s.Status == "pending" {
		s.Status = "expired"
		s.UpdatedAt = time.Now().UTC()
		stopCmd, stopTerm = detachCommandCodeLoginProcessLocked(s)
		persistCommandCodeAuthLocked()
	}
	c := *s
	commandCodeAuthMu.Unlock()
	stopCommandCodeLoginProcess(stopCmd, stopTerm)
	return &c, nil
}

// CommandCodeAuthURL rewrites the CLI's localhost callback through Cuan so a
// browser on the user's device can complete a login running on the server.
func CommandCodeAuthURL(id, raw, publicBase string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	q := u.Query()
	q.Set("callback", strings.TrimRight(publicBase, "/")+"/api/v1/agents/commandcode/callback?session_id="+url.QueryEscape(id))
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func ForwardCommandCodeCallback(id string, values url.Values) error {
	commandCodeAuthMu.Lock()
	loadCommandCodeAuthLocked()
	s := commandCodeAuth[id]
	port := 0
	if s != nil {
		port = s.callbackPort
	}
	commandCodeAuthMu.Unlock()
	if port == 0 {
		return errors.New("CommandCode login session is not ready")
	}
	values.Del("session_id")
	// The CLI's localhost callback listens for a POST form submission only;
	// a GET is answered with 405 Method Not Allowed, which used to surface to
	// the browser as a 502 and dead-ended the whole sign-in. Forward the
	// provider's query parameters as a POST form instead.
	resp, err := (&http.Client{Timeout: 10 * time.Second}).PostForm(
		"http://127.0.0.1:"+strconv.Itoa(port)+"/callback",
		values,
	)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	// 405 means the listener did not accept the request at all — the exact
	// dead-end this bridge used to hit by GETting. A 4xx for bad/stale provider
	// parameters is the listener answering normally, and the real sign-in is
	// verified from the brain HOME afterwards, so it is not a bridge failure.
	// A 5xx means the listener itself is broken.
	if resp.StatusCode == http.StatusMethodNotAllowed || resp.StatusCode >= 500 {
		return fmt.Errorf("CommandCode login callback failed to answer the sign-in (HTTP %d)", resp.StatusCode)
	}
	return nil
}
func CompleteCommandCodeAuth(id, owner string, authenticated, verified bool, message string) (*CommandCodeAuthSession, error) {
	commandCodeAuthMu.Lock()
	loadCommandCodeAuthLocked()
	s := commandCodeAuth[id]
	if s == nil || s.OwnerID != owner {
		commandCodeAuthMu.Unlock()
		return nil, errors.New("Sign-in session is unavailable")
	}
	if s.Status == "cancelled" || s.Status == "expired" {
		commandCodeAuthMu.Unlock()
		return nil, errors.New("Sign-in session is no longer active")
	}
	if time.Now().UTC().After(s.ExpiresAt) {
		s.Status = "expired"
		s.UpdatedAt = time.Now().UTC()
		stopCmd, stopTerm := detachCommandCodeLoginProcessLocked(s)
		persistCommandCodeAuthLocked()
		commandCodeAuthMu.Unlock()
		stopCommandCodeLoginProcess(stopCmd, stopTerm)
		return nil, errors.New("Sign-in session expired")
	}
	s.Authenticated = authenticated
	s.Status = "authenticated"
	s.UpdatedAt = time.Now().UTC()
	accountID := s.AccountID
	home := s.home
	if home == "" && accountID != "" {
		if h, err := ProviderAccountHome(owner, accountID); err == nil {
			home = h
		}
	}
	// The confirmation is only honest if the CLI actually wrote the sign-in into
	// the brain's HOME. Report that evidence instead of trusting the click.
	verified = verified && home != "" && IsCommandCodeLoggedInInDir(home)
	s.Verified = verified
	if verified {
		s.Message = message
	} else {
		s.Message = "Sign-in has not completed yet. Finish the provider login in the browser, then confirm again."
	}
	stopCmd, stopTerm := detachCommandCodeLoginProcessLocked(s)
	persistCommandCodeAuthLocked()
	c := *s
	commandCodeAuthMu.Unlock()
	stopCommandCodeLoginProcess(stopCmd, stopTerm)

	// The browser finished the sign-in the CLI wrote into this brain's HOME, so
	// record it on the account: the pool leases only an account whose CLI
	// sign-in is present. Done outside the auth mutex because it takes the
	// account mutex, the reverse of this lock order.
	if accountID != "" {
		markCommandCodeAccountSignedIn(owner, accountID)
	}
	return &c, nil
}
func CancelCommandCodeAuth(id, owner string) error {
	commandCodeAuthMu.Lock()
	loadCommandCodeAuthLocked()
	s := commandCodeAuth[id]
	if s == nil || s.OwnerID != owner {
		commandCodeAuthMu.Unlock()
		return errors.New("Sign-in session is unavailable")
	}
	if s.Status == "cancelled" || s.Status == "authenticated" {
		stopCmd, stopTerm := detachCommandCodeLoginProcessLocked(s)
		commandCodeAuthMu.Unlock()
		stopCommandCodeLoginProcess(stopCmd, stopTerm)
		return nil
	}
	s.Status = "cancelled"
	s.UpdatedAt = time.Now().UTC()
	stopCmd, stopTerm := detachCommandCodeLoginProcessLocked(s)
	persistCommandCodeAuthLocked()
	commandCodeAuthMu.Unlock()
	stopCommandCodeLoginProcess(stopCmd, stopTerm)
	return nil
}

// CompleteCommandCodeAuthWithKey signs a hosted CommandCode brain in from a
// pasted API key — the only route that works when Cuan is not on the user's own
// machine, because the provider accepts no callback except a localhost one.
// The CLI's login screen watches stdin for "Paste your API key here", so the key
// is written into the in-flight login PTY; the CLI then verifies it and writes a
// real sign-in into the brain's HOME. Nothing is recorded as verified until the
// HOME actually holds the sign-in.
func CompleteCommandCodeAuthWithKey(id, owner, apiKey string) (*CommandCodeAuthSession, error) {
	apiKey = strings.TrimSpace(apiKey)
	if len(apiKey) < 8 {
		return nil, errors.New("CommandCode API key is required (at least 8 characters)")
	}
	commandCodeAuthMu.Lock()
	loadCommandCodeAuthLocked()
	s := commandCodeAuth[id]
	if s == nil || s.OwnerID != owner {
		commandCodeAuthMu.Unlock()
		return nil, errors.New("Sign-in session is unavailable")
	}
	if s.Status == "cancelled" || s.Status == "expired" {
		commandCodeAuthMu.Unlock()
		return nil, errors.New("Sign-in session is no longer active")
	}
	term := s.terminal
	home := s.home
	accountID := s.AccountID
	commandCodeAuthMu.Unlock()

	if term == nil {
		return nil, errors.New("The CommandCode login is not running; start the sign-in again")
	}
	// Feed the key into the login prompt, then submit it. The TUI consumes the
	// pasted key on its own, so the terminating Enter must follow separately —
	// one combined "key\r" lands in the field but never submits.
	if _, err := term.WriteString(apiKey); err != nil {
		return nil, fmt.Errorf("could not submit the API key to CommandCode login: %w", err)
	}
	time.Sleep(700 * time.Millisecond)
	if _, err := term.WriteString("\r"); err != nil {
		return nil, fmt.Errorf("could not confirm the API key to CommandCode login: %w", err)
	}

	// The CLI validates the key against the provider before writing auth.json, so
	// poll the brain HOME for the real sign-in instead of trusting the write.
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if home != "" && IsCommandCodeLoggedInInDir(home) {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}

	verified := home != "" && IsCommandCodeLoggedInInDir(home)
	commandCodeAuthMu.Lock()
	s.Authenticated = verified
	if verified {
		s.Status = "authenticated"
	}
	s.Verified = verified
	s.UpdatedAt = time.Now().UTC()
	if verified {
		s.Message = "CommandCode subscription is connected"
	} else if s.Message == "" {
		s.Message = "CommandCode did not accept the API key. Check the key is valid and from commandcode.ai/settings/keys, then try again."
	}
	persistCommandCodeAuthLocked()
	c := *s
	commandCodeAuthMu.Unlock()

	if verified && accountID != "" {
		markCommandCodeAccountSignedIn(owner, accountID)
	}
	if !verified {
		return &c, errors.New(s.Message)
	}
	return &c, nil
}
