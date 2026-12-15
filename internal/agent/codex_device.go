package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/buchin/cuan/internal/taskprocess"
)

const CodexDeviceVerificationURL = "https://auth.openai.com/codex/device"

var (
	codexLoginANSI = regexp.MustCompile("\\x1b\\[[0-9;]*m")
	codexLoginCode = regexp.MustCompile(`(?im)one-time code[^\r\n]*\r?\n[ \t]+([A-Z0-9]{4}-[A-Z0-9]{4,8})[ \t]*\r?$`)
)

type codexDeviceOutput struct {
	log    codexProbeLog
	onCode func(string)
}

func (out *codexDeviceOutput) Write(p []byte) (int, error) {
	n, err := out.log.Write(p)
	if out.onCode != nil {
		plain := codexLoginANSI.ReplaceAllString(out.log.String(), "")
		match := codexLoginCode.FindStringSubmatch(plain)
		if len(match) == 2 && strings.Contains(plain, CodexDeviceVerificationURL) {
			out.onCode(match[1])
			out.onCode = nil
		}
	}
	return n, err
}

// RunCodexDeviceLogin runs the official CLI in a temporary profile. Its only
// retained output is supplied to persist after Codex confirms ChatGPT sign-in.
func RunCodexDeviceLogin(ctx context.Context, onCode func(string), persist func([]byte) error) error {
	bin, err := DefaultBinaryManager().InstallBinary(ctx, HarnessCodex)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		log.Printf("Could not prepare the Codex CLI: %v", err)
		return errors.New("Cuan could not prepare Codex. Try signing in again.")
	}
	profile, err := os.MkdirTemp(codexRuntimeBase(), "cuan-codex-login-")
	if err != nil {
		return errors.New("Could not prepare private Codex sign-in.")
	}
	defer os.RemoveAll(profile)
	home, err := PrepareCodexHome(profile)
	if err != nil {
		return errors.New("Could not prepare private Codex sign-in.")
	}

	args := append(CodexFileAuthArgs(), "login", "--device-auth")
	cmd := codexPrivateCommand(ctx, bin.Path, profile, home, args...)
	output := &codexDeviceOutput{onCode: onCode}
	cmd.Stdout, cmd.Stderr = output, output
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("Codex sign-in did not complete. Enable device-code login in ChatGPT security settings and try again.")
	}
	if err := checkCodexSubscription(ctx, bin.Path, profile, home); err != nil {
		return err
	}
	auth, err := readCodexSubscription(filepath.Join(home, "auth.json"))
	if err != nil {
		return err
	}
	return persist(auth)
}

func codexPrivateCommand(ctx context.Context, binary, profile, home string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Dir = profile
	cmd.Env = []string{"HOME=" + profile, "CODEX_HOME=" + home}
	for _, name := range []string{"PATH", "LANG", "LC_ALL", "SSL_CERT_FILE", "SSL_CERT_DIR", "CODEX_CA_CERTIFICATE"} {
		if value, ok := os.LookupEnv(name); ok {
			cmd.Env = append(cmd.Env, name+"="+value)
		}
	}
	cmd.SysProcAttr = taskprocess.SysProcAttr()
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return os.ErrProcessDone
		}
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = 2 * time.Second
	return cmd
}

func checkCodexSubscription(ctx context.Context, bin, profile, home string) error {
	args := append(CodexFileAuthArgs(), "login", "status")
	cmd := codexPrivateCommand(ctx, bin, profile, home, args...)
	output := &codexProbeLog{}
	cmd.Stdout, cmd.Stderr = output, output
	if cmd.Run() != nil || !strings.Contains(strings.ToLower(output.String()), "logged in using chatgpt") {
		return errors.New("Codex did not confirm a ChatGPT sign-in.")
	}
	return nil
}

func readCodexSubscription(path string) ([]byte, error) {
	stat, err := os.Lstat(path)
	if err != nil || !stat.Mode().IsRegular() || stat.Size() > 64<<10 {
		return nil, errors.New("The Codex sign-in cache is missing or invalid.")
	}
	raw, err := os.ReadFile(path)
	if err != nil || !validCodexSubscription(raw) {
		return nil, errors.New("The Codex sign-in cache could not be verified.")
	}
	return raw, nil
}

func validCodexSubscription(raw []byte) bool {
	var saved struct {
		AuthMode string `json:"auth_mode"`
		Tokens   struct {
			AccessToken  string `json:"access_token"`
			RefreshToken string `json:"refresh_token"`
		} `json:"tokens"`
	}
	return json.Unmarshal(raw, &saved) == nil && (saved.AuthMode == "" || saved.AuthMode == "chatgpt") &&
		saved.Tokens.AccessToken != "" && saved.Tokens.RefreshToken != ""
}

func createCodexCredentialFile(dir, name string, content []byte) error {
	file, err := os.CreateTemp(dir, ".codex-credentials-*")
	if err != nil {
		return err
	}
	tmp := file.Name()
	defer os.Remove(tmp)
	_, writeErr := file.Write(content)
	closeErr := file.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		return fmt.Errorf("write private Codex credential: %w", err)
	}
	return os.Rename(tmp, filepath.Join(dir, name))
}

func verifyCodexAccount(ctx context.Context, owner string, account *ProviderAccount, profile string) (*ProviderAccount, error) {
	bin := DefaultBinaryManager().DetectHarness(HarnessCodex)
	if !bin.Installed || bin.Path == "" {
		return nil, errors.New("Codex CLI is unavailable on this server")
	}
	home, release, err := OpenCodexRunHome(profile)
	if err != nil {
		return nil, err
	}
	defer release()
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	checked := time.Now().UTC()
	if err := checkCodexSubscription(ctx, bin.Path, profile, home); err != nil {
		return nil, err
	}
	if err := withCodexSubscriptionRPC(ctx, bin.Path, profile, home, func(codexRPCCall) error { return nil }); err != nil {
		if isCodexAuthRevokedError(err) {
			_, _ = ReconcileCodexAuthRevoked(owner, account.ID, codexAuthRevokedMessage)
			return nil, errors.New(codexAuthRevokedMessage)
		}
	}
	accountProfileMu.Lock()
	defer accountProfileMu.Unlock()
	current, err := GetProviderAccount(owner, account.ID)
	if err != nil {
		return nil, err
	}
	current.LastCheckedAt = &checked
	current.VerifiedAt = &checked
	if raw, err := readCodexSubscription(filepath.Join(home, "auth.json")); err == nil {
		current.Email, current.AccountIdentifier = codexSubscriptionIdentity(raw)
	}
	current.Message = "ChatGPT sign-in verified"
	current.AuthRequired = false
	if current.State == "login_required" || current.State == "unknown" {
		current.State = "verified"
		// A recovered sign-in must not keep advertising the previous failure's
		// capacity retry: the drawer showed "Next capacity check" for a brain
		// that was actually verified again.
		current.QuotaRetryAt = nil
		delete(current.ModelCooldowns, "")
	}
	if err := saveProviderAccount(current); err != nil {
		return nil, err
	}
	return current, nil
}
