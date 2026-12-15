package agent

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/buchin/cuan/internal/taskprocess"
)

// ProbeCodexConnection tests the same Responses route as task execution in an
// empty private workspace. No user prompt, project files, or Cuan tools enter
// the probe.
func ProbeCodexConnection(ctx context.Context, key, endpoint, model string) BYOKProbeResult {
	result := BYOKProbeResult{State: BYOKUnknown, Model: model}
	if key == "" {
		result.State = BYOKKeyRejected
		result.Message = "Enter an API key for this Codex brain."
		return result
	}
	binary := DefaultBinaryManager().DetectHarness(HarnessCodex)
	if !binary.Installed || binary.Path == "" {
		result.Message = "Codex CLI is unavailable on this server."
		return result
	}
	workspace, err := os.MkdirTemp("", "cuan-codex-check-")
	if err != nil {
		result.Message = "Could not prepare the private Codex connection check."
		return result
	}
	defer os.RemoveAll(workspace)
	home, err := PrepareCodexHome(workspace)
	if err != nil {
		result.Message = "Could not prepare the private Codex connection check."
		return result
	}
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	reply := filepath.Join(workspace, "reply.txt")
	args := []string{"exec", "--ignore-user-config", "--ephemeral", "--skip-git-repo-check", "--sandbox", "read-only", "--output-last-message", reply}
	args = append(args, CodexFileAuthArgs()...)
	args = append(args, CodexModelArgs(model)...)
	args = append(args, CodexResponsesArgs(endpoint)...)
	args = append(args, "-")
	cmd := exec.CommandContext(ctx, binary.Path, args...)
	cmd.Dir = workspace
	cmd.Env = []string{"HOME=" + workspace, "CODEX_HOME=" + home, "OPENAI_API_KEY=" + key}
	for _, name := range []string{"PATH", "LANG", "LC_ALL", "SSL_CERT_FILE", "SSL_CERT_DIR", "CODEX_CA_CERTIFICATE"} {
		if value, ok := os.LookupEnv(name); ok {
			cmd.Env = append(cmd.Env, name+"="+value)
		}
	}
	cmd.Stdin = strings.NewReader("Reply with the single word READY. Do not call tools.")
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
	probeLog := &codexProbeLog{}
	cmd.Stderr = probeLog
	if err := cmd.Run(); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			result.Message = "The Codex connection check timed out. Try again."
			return result
		}
		diagnostic := strings.ToLower(probeLog.String())
		switch {
		case strings.Contains(diagnostic, "429 too many requests"), strings.Contains(diagnostic, "insufficient_quota"), strings.Contains(diagnostic, "usage limit"):
			result.State = BYOKQuotaEmpty
			result.Message = "The Codex account has reached its usage limit."
		case strings.Contains(diagnostic, "401 unauthorized"), strings.Contains(diagnostic, "403 forbidden"), strings.Contains(diagnostic, "invalid_api_key"):
			result.State = BYOKKeyRejected
			result.Message = "The provider rejected the Codex API key."
		default:
			result.Message = "Codex could not get a response. Check that the selected model supports the Responses API at this endpoint."
		}
		return result
	}
	data, err := os.ReadFile(reply)
	if err != nil || strings.TrimSpace(string(data)) == "" {
		result.Message = "Codex exited without a reply from the selected model."
		return result
	}
	result.State = BYOKAvailable
	result.Available = true
	result.Message = "Codex answered using this account."
	return result
}

// Retain bounded diagnostics for classification without exposing raw provider
// output, which may contain unsafe response details.
type codexProbeLog struct {
	data []byte
}

func (out *codexProbeLog) Write(p []byte) (int, error) {
	if remaining := (16 << 10) - len(out.data); remaining > 0 {
		out.data = append(out.data, p[:min(len(p), remaining)]...)
	}
	return len(p), nil
}

func (out *codexProbeLog) String() string { return string(out.data) }
