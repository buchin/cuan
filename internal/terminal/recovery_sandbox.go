package terminal

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/browserruntime"
)

const recoveryCodexPath = "/cuan-runtime/codex-bin/codex"

func recoveryCodexMounts(bin string) ([]string, error) {
	codex, err := filepath.EvalSymlinks(bin)
	if err != nil {
		return nil, errors.New("recovery Codex binary is unavailable")
	}
	binDir := filepath.Dir(codex)
	host := filepath.Join(binDir, "codex-code-mode-host")
	info, err := os.Stat(host)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return nil, errors.New("recovery Codex installation is missing its bundled tool host")
	}
	root := filepath.Dir(binDir)
	if filepath.Base(binDir) == "bin" && strings.HasPrefix(filepath.Base(root), ".codex-") {
		return []string{"--ro-bind", binDir, filepath.Dir(recoveryCodexPath)}, nil
	}
	return []string{"--ro-bind", codex, recoveryCodexPath,
		"--ro-bind", host, filepath.Join(filepath.Dir(recoveryCodexPath), filepath.Base(host))}, nil
}

func prepareRecoverySandbox(ctx context.Context, payload ProjectWorkerPayload, bin string, args, env []string) (string, []string, []string, func(), error) {
	fail := func(err error) (string, []string, []string, func(), error) { return "", nil, nil, nil, err }
	if runtime.GOOS != "linux" || agent.HarnessCodex != payload.Provider {
		return fail(errors.New("recovery sandbox requires native Linux and Codex"))
	}
	sandbox := "/opt/cuan/runtime/bwrap"
	if _, err := os.Stat(sandbox); err != nil {
		sandbox = "/usr/bin/bwrap"
	}
	if _, err := os.Stat(sandbox); err != nil {
		return fail(errors.New("recovery sandbox runtime is unavailable"))
	}
	workspace, err := filepath.EvalSymlinks(payload.WorkDir)
	if err != nil || workspace != payload.WorkDir || workspace == "/" || !filepath.IsAbs(workspace) {
		return fail(errors.New("recovery worktree must be a canonical directory"))
	}
	gitCommonDir := func(path string) (string, error) {
		cmd := exec.CommandContext(ctx, "git", "-C", path, "rev-parse", "--path-format=absolute", "--git-common-dir")
		output, err := cmd.Output()
		if err != nil {
			return "", err
		}
		return filepath.EvalSymlinks(strings.TrimSpace(string(output)))
	}
	common, err := gitCommonDir(payload.RecoveryRepository)
	if err != nil || common == "/" || !filepath.IsAbs(common) {
		return fail(errors.New("recovery repository metadata is unavailable"))
	}
	worktreeCommon, err := gitCommonDir(workspace)
	if err != nil || worktreeCommon != common {
		return fail(errors.New("recovery worktree does not belong to the saved repository"))
	}
	gitPointer := filepath.Join(workspace, ".git")
	if info, err := os.Lstat(gitPointer); err != nil || !info.Mode().IsRegular() {
		return fail(errors.New("recovery worktree requires a linked Git checkout"))
	}

	values := map[string]string{}
	for _, entry := range env {
		key, value, ok := strings.Cut(entry, "=")
		if ok {
			values[key] = value
		}
	}
	if !strings.HasPrefix(values["CUAN_AUTH_TOKEN"], "cuan-pt-v1.") || values["CUAN_PROJECT_TERMINAL_GIT"] != "1" {
		return fail(errors.New("recovery terminal requires scoped Git authorization"))
	}
	if values["OPENAI_API_KEY"] != "" || values["CUSTOM_API_KEY"] != "" {
		return fail(errors.New("recovery terminal currently requires a Codex subscription account"))
	}
	profile, err := filepath.EvalSymlinks(values["CODEX_HOME"])
	if err != nil || !filepath.IsAbs(profile) || profile == "/" {
		return fail(errors.New("recovery Codex profile is unavailable"))
	}
	info, err := os.Stat(profile)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return fail(errors.New("recovery Codex profile is not private"))
	}
	codexMounts, err := recoveryCodexMounts(bin)
	if err != nil {
		return fail(err)
	}
	executable, err := os.Executable()
	if err != nil {
		return fail(err)
	}
	scratch, err := os.MkdirTemp("", "cuan-recovery-")
	if err != nil {
		return fail(err)
	}
	brokerCtx, cancel := context.WithCancel(ctx)
	cleanup := func() {
		cancel()
		_ = os.RemoveAll(scratch)
	}
	var listeners []net.Listener
	for _, name := range []string{"https.sock", "mcp.sock"} {
		listener, err := net.Listen("unix", filepath.Join(scratch, name))
		if err != nil {
			for _, opened := range listeners {
				_ = opened.Close()
			}
			cleanup()
			return fail(err)
		}
		listeners = append(listeners, listener)
	}

	hostEnv := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "CUAN_RECOVERY_MCP=1"}
	scoped := extractCuanMCPEnv(env)
	for _, name := range []string{"CUAN_API_URL", "CUAN_AUTH_TOKEN", "CUAN_AGENT_ID", "CUAN_PROJECT_TERMINAL_ID", "CUAN_PROJECT_TERMINAL_SCOPE", "CUAN_PROJECT_TERMINAL_TASK_ID", "CUAN_PROJECT_TERMINAL_ATTEMPT_ID", "CUAN_PROJECT_TERMINAL_GIT", "GIT_AUTHOR_NAME", "GIT_AUTHOR_EMAIL", "GIT_COMMITTER_NAME", "GIT_COMMITTER_EMAIL"} {
		if value := scoped[name]; value != "" {
			hostEnv = append(hostEnv, name+"="+value)
		}
	}
	startRecoveryBrokers(brokerCtx, listeners[0], listeners[1], workspace, hostEnv)

	bwrap := []string{"--die-with-parent", "--unshare-all", "--cap-drop", "ALL", "--clearenv", "--proc", "/proc", "--remount-ro", "/proc", "--dev", "/dev", "--tmpfs", "/tmp"}
	for _, path := range []string{"/usr", "/bin", "/lib", "/lib64", "/etc/ssl", "/etc/fonts", "/etc/ld.so.cache", "/etc/hosts", "/etc/nsswitch.conf"} {
		if _, err := os.Stat(path); err == nil {
			bwrap = append(bwrap, "--ro-bind", path, path)
		}
	}
	bwrap = append(bwrap, codexMounts...)
	bwrap = append(bwrap, "--bind", workspace, workspace, "--ro-bind", gitPointer, gitPointer, "--ro-bind", common, common, "--bind", profile, "/cuan-profile",
		"--ro-bind", executable, "/cuan-runtime/terminal",
		"--ro-bind", filepath.Join(scratch, "https.sock"), recoveryProxySocket, "--ro-bind", filepath.Join(scratch, "mcp.sock"), recoveryMCPSocket,
		"--dir", "/home/codex", "--setenv", "HOME", "/home/codex", "--setenv", "CODEX_HOME", "/cuan-profile",
		"--setenv", "PATH", "/usr/local/bin:/usr/bin:/bin", "--setenv", "TERM", "xterm-256color", "--setenv", "TMPDIR", "/tmp",
		"--setenv", "LANG", "C.UTF-8")
	browser := browserruntime.InstalledEnvironment()
	for _, name := range []string{"CUAN_BROWSER_MODULE", "PLAYWRIGHT_BROWSERS_PATH"} {
		if path := browser[name]; filepath.IsAbs(path) {
			bwrap = append(bwrap, "--ro-bind", path, path, "--setenv", name, path)
		}
	}
	// Do not grant Codex bypass flags on a fallback path. They exist only
	// behind syscall, mount and network isolation established by Bubblewrap.
	codexArgs := []string{"--dangerously-bypass-approvals-and-sandbox"}
	for i := 0; i < len(args); i++ {
		if slices.Contains([]string{"--sandbox", "--ask-for-approval"}, args[i]) {
			i++
			continue
		}
		if args[i] == "-c" && i+1 < len(args) && strings.HasPrefix(args[i+1], "mcp_servers.cuan-inspect.") {
			i++
			continue
		}
		codexArgs = append(codexArgs, args[i])
	}
	codexArgs = append(codexArgs, agent.CodexMCPArgs("/cuan-runtime/terminal", []string{"worker-recovery-mcp"}, nil)...)
	codexArgs = append(codexArgs, "-c", "mcp_servers.cuan-inspect.tool_timeout_sec=600")
	bwrap = append(bwrap, "--chdir", workspace, "--", "/cuan-runtime/terminal", "worker-recovery-guest", recoveryCodexPath)
	bwrap = append(bwrap, codexArgs...)
	return sandbox, bwrap, nil, cleanup, nil
}
