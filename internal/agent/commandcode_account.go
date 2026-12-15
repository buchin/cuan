package agent

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// A CommandCode brain is a first-class provider account, like an Antigravity
// profile: it owns a private HOME, and the CommandCode CLI resolves its sign-in
// from that HOME (verified: the CLI reads $HOME/.commandcode/auth.json and
// ignores COMMAND_CODE_HOME). Giving every CommandCode brain its own account
// home is what lets the pool lease it for chat, tasks, and every terminal while
// keeping one account's sign-in from leaking into another.
const commandCodeProvider = ProviderCommandCode

// CommandCodeAuthFilePath is the CLI's own sign-in store inside a HOME.
func CommandCodeAuthFilePath(home string) string {
	return filepath.Join(strings.TrimSpace(home), ".commandcode", "auth.json")
}

// IsCommandCodeLoggedInInDir reports whether a HOME holds a usable CommandCode
// sign-in. The CLI writes an auth.json with an apiKey/userId once login
// completes; an empty or malformed file is treated as not signed in.
func IsCommandCodeLoggedInInDir(home string) bool {
	return readCommandCodeAuth(home).loggedIn()
}

// IsCommandCodeSubscription reports whether this is a CLI-sign-in CommandCode
// brain (its own HOME holds the sign-in), as opposed to a BYOK-materialised
// API-key brain sharing the provider store. Only the subscription form has a
// billing-period quota window to read.
func (a *ProviderAccount) IsCommandCodeSubscription() bool {
	return a != nil && strings.EqualFold(a.Provider, ProviderCommandCode) && !strings.HasPrefix(a.ID, "byok_")
}

type commandCodeProfileAuth struct {
	APIKey string `json:"apiKey"`
	UserID string `json:"userId"`
}

func (auth commandCodeProfileAuth) loggedIn() bool {
	return strings.TrimSpace(auth.APIKey) != "" || strings.TrimSpace(auth.UserID) != ""
}

func readCommandCodeAuth(home string) commandCodeProfileAuth {
	if strings.TrimSpace(home) == "" {
		return commandCodeProfileAuth{}
	}
	raw, err := os.ReadFile(CommandCodeAuthFilePath(home))
	if err != nil {
		return commandCodeProfileAuth{}
	}
	var auth commandCodeProfileAuth
	if json.Unmarshal(raw, &auth) != nil {
		return commandCodeProfileAuth{}
	}
	return auth
}

// commandCodeAccountInRoot returns the owner's CommandCode provider account
// that this label/model call identifies (not the legacy service profile). A
// brain recorded under a specific label is matched only by that same label; a
// generic label matches only a brain recorded under a generic label. The model
// must match whenever both sides name one. The caller must not hold
// accountProfileMu.
func commandCodeAccountInRoot(owner, label, model string) *ProviderAccount {
	entries, err := os.ReadDir(accountRoot())
	if err != nil {
		return nil
	}
	wantSlug := slugifyLabel(label)
	wantGeneric := byokLabelIsGeneric(commandCodeProvider, label)
	wantModel := strings.TrimSpace(model)
	if wantModel == "default" {
		wantModel = ""
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		a, err := GetProviderAccount(owner, entry.Name())
		if err != nil || a == nil || a.Legacy {
			continue
		}
		if !strings.EqualFold(a.Provider, commandCodeProvider) {
			continue
		}
		gotGeneric := byokLabelIsGeneric(commandCodeProvider, a.Label)
		if wantGeneric {
			if !gotGeneric {
				continue
			}
		} else if slugifyLabel(a.Label) != wantSlug {
			continue
		}
		if wantModel != "" && a.ModelID != "" && !strings.EqualFold(strings.TrimSpace(a.ModelID), wantModel) {
			continue
		}
		return a
	}
	return nil
}

// EnsureCommandCodeAccount returns the owner's CommandCode subscription brain
// for this label/model, creating it (with its own HOME) on first use. Each
// distinct label/model pair is a distinct brain, so a second subscription
// never reuses — and shares the sign-in of — the first; an identical retry
// reconciles to the existing account instead of spawning a duplicate.
func EnsureCommandCodeAccount(owner, label, model string) (*ProviderAccount, error) {
	owner = strings.TrimSpace(owner)
	if owner == "" {
		return nil, errors.New("an owner is required")
	}
	accountProfileMu.Lock()
	defer accountProfileMu.Unlock()
	if existing := commandCodeAccountInRoot(owner, label, model); existing != nil {
		changed := false
		if strings.TrimSpace(label) != "" && byokLabelIsGeneric(commandCodeProvider, existing.Label) && !byokLabelIsGeneric(commandCodeProvider, label) && existing.Label != label {
			existing.Label = label
			changed = true
		}
		if strings.TrimSpace(model) != "" && model != "default" && existing.ModelID != model {
			existing.ModelID = model
			changed = true
		}
		if changed {
			if err := saveProviderAccount(existing); err != nil {
				return nil, err
			}
		}
		return existing, nil
	}

	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, err
	}
	a := &ProviderAccount{
		ID:        "acct_" + hex.EncodeToString(nonce[:]),
		OwnerID:   owner,
		Label:     defaultProviderName(commandCodeProvider),
		Provider:  commandCodeProvider,
		ModelID:   strings.TrimSpace(model),
		State:     "login_required",
		CreatedAt: time.Now().UTC(),
	}
	if strings.TrimSpace(label) != "" {
		a.Label = strings.TrimSpace(label)
	}
	dir, err := accountDirectory(a.ID)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(dir, "home"), 0700); err != nil {
		return nil, err
	}
	if err := saveProviderAccount(a); err != nil {
		return nil, err
	}
	return a, nil
}

// commandCodeLoginEnvironment returns the environment for an interactive
// `commandcode login`. It isolates the CLI to the brain's own HOME like every
// other launch, but it must NOT set CI: present-but-empty counts as headless for
// the CommandCode CLI, and in headless mode `commandcode login` skips the
// browser/API-key prompt entirely, prints nothing openable and exits. That is
// why the "Masuk via Browser" button opened no tab. A login also never needs
// the Antigravity/Google variables the shared profile environment injects.
//
// The CLI opens the sign-in URL with the host's browser (the `open` npm package
// calling `open`/`xdg-open`). The person signing in is on another machine, so a
// browser launched here points at the CLI's own 127.0.0.1 callback and dead-ends
// with "can't connect to 127.0.0.1:<port>". Neutralising those openers keeps the
// CLI to printing the link, which Cuan rewrites through its own callback and
// hands to the real browser.
func commandCodeLoginEnvironment(home string) []string {
	env := []string{
		"HOME=" + home,
		"XDG_CONFIG_HOME=" + filepath.Join(home, ".config"),
		"XDG_DATA_HOME=" + filepath.Join(home, ".local", "share"),
		"XDG_CACHE_HOME=" + filepath.Join(home, ".cache"),
		"TERM=xterm-256color",
	}
	for _, key := range []string{"PATH", "LANG", "LC_ALL", "SSL_CERT_FILE", "SSL_CERT_DIR", "TMPDIR"} {
		if value, ok := os.LookupEnv(key); ok {
			if key == "PATH" {
				value = commandCodeNoBrowserPath(home, value)
			}
			env = append(env, key+"="+value)
		}
	}
	return env
}

// commandCodeNoBrowserPath prepends a directory of no-op browser openers to PATH
// so `commandcode login` cannot launch a browser on the server. Both `open`
// (macOS) and `xdg-open` (Linux) are shadowed; the CLI still prints the link.
func commandCodeNoBrowserPath(home, pathValue string) string {
	dir := filepath.Join(home, ".cuan-login-shims")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return pathValue
	}
	shim := "#!/bin/sh\n# Cuan: the human signs in on another machine; Cuan opens the link.\nexit 0\n"
	for _, name := range []string{"open", "xdg-open"} {
		file := filepath.Join(dir, name)
		if fi, err := os.Stat(file); err == nil && fi.Mode()&0111 != 0 {
			continue
		}
		if err := os.WriteFile(file, []byte(shim), 0755); err != nil {
			return pathValue
		}
	}
	if pathValue == "" {
		return dir
	}
	return dir + string(os.PathListSeparator) + pathValue
}

// CommandCodeBrainStatus reports the owner's CommandCode brain, creating it if
// the owner has none yet, so UI status reflects the brain the CLI signs into.
func CommandCodeBrainStatus(owner string) (*ProviderAccount, error) {
	owner = strings.TrimSpace(owner)
	if owner == "" {
		return nil, errors.New("an owner is required")
	}
	if existing := commandCodeAccountInRoot(owner, "", ""); existing != nil {
		return GetProviderAccount(owner, existing.ID)
	}
	return EnsureCommandCodeAccount(owner, "", "")
}

// verifyCommandCodeAccount re-checks a CommandCode brain from its own HOME. The
// CLI session is the source of truth; a missing/dirty state becomes
// login_required instead of a false "unavailable" from the Google probe.
func verifyCommandCodeAccount(a *ProviderAccount, owner, home string) (*ProviderAccount, error) {
	if a.Legacy {
		return a, nil
	}
	now := time.Now().UTC()
	a.LastCheckedAt = &now
	if strings.HasPrefix(a.ID, "byok_") {
		// A BYOK-materialised CommandCode brain keeps its key in the provider store.
		key, _ := DefaultAIProviderStore().GetDecryptedAPIKey(a.Provider)
		a.CredentialsPresent = isBYOKProviderConfigured(a.Provider) || key != ""
	} else {
		auth := readCommandCodeAuth(home)
		a.CredentialsPresent = auth.loggedIn()
		a.AccountIdentifier = displayAccountIdentifier(auth.UserID)
	}
	if !a.CredentialsPresent {
		a.State = "login_required"
		a.AuthRequired = true
		a.VerifiedAt = nil
		a.Message = "Complete CommandCode sign-in for this brain"
	} else {
		a.State = "verified"
		a.AuthRequired = false
		a.VerifiedAt = &now
		a.Message = "CommandCode subscription is connected"
		if a.ModelID != "" {
			a.Message += " using " + a.ModelID
		}
	}
	accountProfileMu.Lock()
	if current, readErr := GetProviderAccount(owner, a.ID); readErr == nil && current != nil {
		// Preserve a concurrent preference edit made during this probe.
		a.Label, a.ModelID = current.Label, current.ModelID
		a.AllowFailover, a.AllowModelFallback = current.AllowFailover, current.AllowModelFallback
		a.ModelCooldowns = current.ModelCooldowns
		a.AgentID, a.ConnectionID = current.AgentID, current.ConnectionID
	}
	err := saveProviderAccount(a)
	accountProfileMu.Unlock()
	if err != nil {
		return nil, err
	}
	return a, nil
}

// markCommandCodeAccountSignedIn records, under the account mutex, whether the
// CLI sign-in now exists in the account's HOME.
func markCommandCodeAccountSignedIn(owner, id string) {
	if owner == "" || id == "" {
		return
	}
	accountProfileMu.Lock()
	defer accountProfileMu.Unlock()
	a, err := GetProviderAccount(owner, id)
	if err != nil || a.Legacy {
		return
	}
	home := ""
	if dir, dirErr := accountDirectory(a.ID); dirErr == nil {
		home = filepath.Join(dir, "home")
	}
	now := time.Now().UTC()
	a.LastCheckedAt = &now
	a.CredentialsPresent = IsCommandCodeLoggedInInDir(home)
	if a.CredentialsPresent {
		a.State = "verified"
		a.AuthRequired = false
		a.VerifiedAt = &now
		a.Message = "CommandCode connection verified"
	} else {
		a.State = "login_required"
		a.AuthRequired = true
		a.VerifiedAt = nil
		a.Message = "Complete CommandCode sign-in"
	}
	_ = saveProviderAccount(a)
}
