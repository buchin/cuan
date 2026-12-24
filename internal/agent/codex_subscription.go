package agent

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
)

const codexSubscriptionFile = "codex-subscription.enc"

func (a *ProviderAccount) IsCodexSubscription() bool {
	return a != nil && a.Provider == HarnessCodex && a.AuthMode == "subscription"
}

// SaveCodexSubscription retains the CLI's verified ChatGPT cache encrypted
// under a new account belonging to the member who started sign-in.
func SaveCodexSubscription(owner string, raw []byte) (*ProviderAccount, error) {
	if !validCodexSubscription(raw) {
		return nil, errors.New("Invalid Codex subscription credential")
	}
	return createProviderAccount(owner, "OpenAI (Codex)", HarnessCodex, func(a *ProviderAccount, dir string) error {
		if err := writeCodexSubscription(dir, raw); err != nil {
			return err
		}
		now := time.Now().UTC()
		a.AuthMode = "subscription"
		a.Email, a.AccountIdentifier = codexSubscriptionIdentity(raw)
		a.CredentialsPresent = true
		a.State = "verified"
		a.Message = "ChatGPT sign-in verified"
		a.LastCheckedAt, a.VerifiedAt = &now, &now
		a.AllowFailover = true
		return nil
	})
}

// ReplaceCodexSubscription swaps a fresh ChatGPT sign-in into an existing
// Codex subscription account whose saved sign-in expired or was revoked. The
// account keeps its id, agent binding, and model settings — only the
// credential and readiness are replaced — so reconnecting never strands the
// broken brain as a duplicate that routing still points at. A healthy
// (verified/quota-limited) account is refused: its credential still works,
// and a different sign-in belongs in a new account.
func ReplaceCodexSubscription(owner, id string, raw []byte) (*ProviderAccount, error) {
	if !validCodexSubscription(raw) {
		return nil, errors.New("Invalid Codex subscription credential")
	}
	accountProfileMu.Lock()
	defer accountProfileMu.Unlock()
	a, err := GetProviderAccount(owner, id)
	if err != nil {
		return nil, err
	}
	if a.Legacy || !a.IsCodexSubscription() {
		return nil, ErrAccountNotFound
	}
	if a.State != "login_required" && a.State != "unavailable" {
		return nil, errors.New("This Codex account is still signed in. Use Check connection instead.")
	}
	dir, err := accountDirectory(id)
	if err != nil {
		return nil, err
	}
	if err := writeCodexSubscription(dir, raw); err != nil {
		return nil, err
	}
	// Drop any plaintext runtime cache built from the revoked sign-in so the
	// next run reopens the fresh credential instead of the stale home (and a
	// still-running cache cannot re-seal the old tokens over the new ones).
	// Coordinate with OpenCodexRunHome leases so a live Codex process never
	// loses its active tmp/arg0 helper binaries underneath it.
	refreshCodexRuntimeCache(dir, raw)
	now := time.Now().UTC()
	a.Email, a.AccountIdentifier = codexSubscriptionIdentity(raw)
	a.CredentialsPresent = true
	a.State = "verified"
	a.AuthRequired = false
	a.Message = "ChatGPT sign-in verified"
	a.LastCheckedAt, a.VerifiedAt = &now, &now
	a.QuotaRetryAt = nil
	a.ModelCooldowns = nil
	if err := saveProviderAccount(a); err != nil {
		return nil, err
	}
	return a, nil
}

// Use the existing vault key when configured. A standalone install gets a
// private random key for Codex, so its refresh tokens never use a public seed.
func codexVaultKey() (string, error) {
	if key := strings.TrimSpace(os.Getenv("VAULT_MASTER_KEY")); key != "" {
		return key, nil
	}
	root := accountRoot()
	guard, err := accountLeaseFile(filepath.Join(root, ".codex-vault.lock"))
	if err != nil {
		return "", err
	}
	defer guard.Close()
	if err := syscall.Flock(int(guard.Fd()), syscall.LOCK_EX); err != nil {
		return "", err
	}
	path := filepath.Join(root, ".codex-vault-key")
	stat, err := os.Lstat(path)
	if err == nil {
		if !stat.Mode().IsRegular() || stat.Mode().Perm() != 0600 || stat.Size() != 64 {
			return "", errors.New("Codex vault key is not private")
		}
		raw, err := os.ReadFile(path)
		return string(raw), err
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	key := hex.EncodeToString(raw)
	return key, createCodexCredentialFile(root, ".codex-vault-key", []byte(key))
}

func writeCodexSubscription(dir string, raw []byte) error {
	key, err := codexVaultKey()
	if err != nil {
		return err
	}
	encrypted, err := EncryptCredential(string(raw), key)
	if err != nil {
		return err
	}
	return createCodexCredentialFile(dir, codexSubscriptionFile, []byte(encrypted))
}

func openSavedCodexSubscription(dir string) ([]byte, error) {
	encrypted, err := os.ReadFile(filepath.Join(dir, codexSubscriptionFile))
	if err != nil {
		return nil, err
	}
	key, err := codexVaultKey()
	if err != nil {
		return nil, err
	}
	decoded, err := DecryptCredential(string(encrypted), key)
	if err != nil || !validCodexSubscription([]byte(decoded)) {
		return nil, errors.New("Could not open saved Codex sign-in")
	}
	return []byte(decoded), nil
}

func codexRuntimeBase() string {
	if runtime.GOOS == "linux" {
		return "/dev/shm"
	}
	return os.TempDir()
}

func isOwnedRuntimeDir(info os.FileInfo) bool {
	if info == nil || !info.IsDir() {
		return false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == uint32(os.Getuid())
}

// refreshCodexRuntimeCache drops the plaintext runtime home when no live Codex
// process holds a shared lease on it. When a live process is active, deleting
// the directory would remove its tmp/arg0 helper binaries (codex-linux-sandbox)
// and break every subsequent exec_command with ENOENT ("Failed to create
// unified exec process: No such file or directory (os error 2)"). In that case
// only auth.json is replaced atomically so the new credential takes effect
// without tearing down the running helper directory.
func refreshCodexRuntimeCache(dir string, raw []byte) {
	home := codexRuntimeHome(filepath.Join(dir, "home"))
	guard, err := accountLeaseFile(filepath.Join(dir, ".codex-auth"))
	if err != nil {
		return
	}
	defer guard.Close()
	if err := syscall.Flock(int(guard.Fd()), syscall.LOCK_EX); err != nil {
		return
	}
	defer func() { _ = syscall.Flock(int(guard.Fd()), syscall.LOCK_UN) }()

	refs, err := accountLeaseFile(filepath.Join(dir, ".codex-auth-users"))
	if err != nil {
		return
	}
	defer refs.Close()
	if err := syscall.Flock(int(refs.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err == nil {
		defer func() { _ = syscall.Flock(int(refs.Fd()), syscall.LOCK_UN) }()
		_ = os.RemoveAll(home)
		return
	}

	info, err := os.Lstat(home)
	if err != nil || !isOwnedRuntimeDir(info) || info.Mode().Perm() != 0700 {
		return
	}
	tmp, err := os.CreateTemp(home, ".auth-*.json")
	if err != nil {
		return
	}
	tmpPath := tmp.Name()
	if err := tmp.Chmod(0600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return
	}
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return
	}
	if err := os.Rename(tmpPath, filepath.Join(home, "auth.json")); err != nil {
		_ = os.Remove(tmpPath)
	}
}

// OpenCodexRunHome shares the native token refresh cache among concurrent
// Codex processes of the same account. Linux keeps plaintext runtime files on
// tmpfs. The last user of the cache encrypts any rotated tokens and removes it.
func OpenCodexRunHome(profile string) (string, func(), error) {
	dir := filepath.Dir(profile)
	sealedPath := filepath.Join(dir, codexSubscriptionFile)
	if _, err := os.Stat(sealedPath); errors.Is(err, os.ErrNotExist) {
		home, err := PrepareCodexHome(profile)
		return home, func() {}, err
	} else if err != nil {
		return "", nil, err
	}

	home := codexRuntimeHome(profile)
	guard, err := accountLeaseFile(filepath.Join(dir, ".codex-auth"))
	if err != nil {
		return "", nil, err
	}
	lock := func() error { return syscall.Flock(int(guard.Fd()), syscall.LOCK_EX) }
	unlock := func() { _ = syscall.Flock(int(guard.Fd()), syscall.LOCK_UN) }
	if err := lock(); err != nil {
		guard.Close()
		return "", nil, err
	}
	refs, err := accountLeaseFile(filepath.Join(dir, ".codex-auth-users"))
	if err != nil {
		unlock()
		guard.Close()
		return "", nil, err
	}
	fail := func(err error) (string, func(), error) {
		refs.Close()
		unlock()
		guard.Close()
		return "", nil, err
	}
	if err := syscall.Flock(int(refs.Fd()), syscall.LOCK_SH); err != nil {
		return fail(err)
	}
	if err := os.Mkdir(home, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return fail(err)
	}
	info, err := os.Lstat(home)
	if err != nil || !isOwnedRuntimeDir(info) {
		return fail(errors.New("Codex runtime profile is not private"))
	}
	authFile := filepath.Join(home, "auth.json")
	if info.Mode().Perm() != 0700 {
		// Codex CLI background maintenance can recreate $CODEX_HOME (plugins/,
		// skills/, .sqlite-maintenance.lock) with umask 0755 after release().
		// Tighten permissions back to 0700 only when it is our own real
		// directory and no plaintext auth.json exists inside it.
		if _, authErr := os.Lstat(authFile); !errors.Is(authErr, os.ErrNotExist) {
			return fail(errors.New("Codex runtime profile is not private"))
		}
		if err := os.Chmod(home, 0700); err != nil {
			return fail(errors.New("Codex runtime profile is not private"))
		}
		info, err = os.Lstat(home)
		if err != nil || !isOwnedRuntimeDir(info) || info.Mode().Perm() != 0700 {
			return fail(errors.New("Codex runtime profile is not private"))
		}
	}
	if _, err := os.Lstat(authFile); errors.Is(err, os.ErrNotExist) {
		raw, err := openSavedCodexSubscription(dir)
		if err != nil {
			return fail(err)
		}
		if err := createCodexCredentialFile(home, "auth.json", raw); err != nil {
			return fail(err)
		}
	} else if err != nil {
		return fail(err)
	}
	unlock()

	persist := func() error {
		sealed, err := os.ReadFile(sealedPath)
		if err != nil {
			return err
		}
		raw, err := readCodexSubscription(authFile)
		if err != nil {
			return err
		}
		key, err := codexVaultKey()
		if err != nil {
			return err
		}
		previous, err := DecryptCredential(string(sealed), key)
		if err != nil || previous == string(raw) {
			return err
		}
		return writeCodexSubscription(dir, raw)
	}
	stop, finished := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(finished)
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				if lock() == nil {
					if err := persist(); err != nil && !errors.Is(err, os.ErrNotExist) {
						log.Printf("Could not save refreshed Codex sign-in")
					}
					unlock()
				}
			}
		}
	}()
	var once sync.Once
	release := func() {
		once.Do(func() {
			close(stop)
			<-finished
			defer guard.Close()
			defer refs.Close()
			if lock() != nil {
				return
			}
			defer unlock()
			_ = syscall.Flock(int(refs.Fd()), syscall.LOCK_UN)
			if syscall.Flock(int(refs.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
				return
			}
			if err := persist(); err != nil && !errors.Is(err, os.ErrNotExist) {
				log.Printf("Could not save refreshed Codex sign-in")
				return
			}
			if err := os.RemoveAll(home); err != nil {
				log.Printf("Could not remove private Codex runtime profile")
			}
		})
	}
	return home, release, nil
}
