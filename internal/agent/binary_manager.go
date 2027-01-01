package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

var (
	ErrBinaryNotInstalled = errors.New("harness binary is not installed")
	ErrUnsupportedHarness = errors.New("unsupported harness binary")
	ErrExecutionTimeout   = errors.New("headless execution timed out")
)

const (
	HarnessClaude      = "claude"
	HarnessCodex       = "codex"
	HarnessGrok        = "grok"
	HarnessOpenCode    = "opencode"
	HarnessAGY         = "agy"
	HarnessCommandCode = "commandcode"

	DefaultExecutionTimeout = 60 * time.Second
	MaxExecutionOutputBytes = 2 * 1024 * 1024 // 2MB
)

// HarnessBinaryStatus represents the availability and location of a CLI harness.
type HarnessBinaryStatus struct {
	Name          string    `json:"name"`
	Installed     bool      `json:"installed"`
	Path          string    `json:"path,omitempty"`
	Version       string    `json:"version,omitempty"`
	Source        string    `json:"source,omitempty"` // "user_local_bin", "system_path", "missing"
	LastCheckedAt time.Time `json:"last_checked_at"`
}

// HeadlessRunRequest encapsulates parameters for headless CLI execution.
type HeadlessRunRequest struct {
	Harness    string            `json:"harness"`
	Prompt     string            `json:"prompt"`
	WorkingDir string            `json:"working_dir,omitempty"`
	Env        map[string]string `json:"env,omitempty"`
	Secrets    []string          `json:"secrets,omitempty"`
	Timeout    time.Duration     `json:"timeout,omitempty"`
	Args       []string          `json:"args,omitempty"`
}

// HeadlessRunResult captures the outcome of running a headless harness command.
type HeadlessRunResult struct {
	Harness      string        `json:"harness"`
	Output       string        `json:"output"`
	ExitCode     int           `json:"exit_code"`
	Duration     time.Duration `json:"duration"`
	FallbackUsed bool          `json:"fallback_used"`
	Error        string        `json:"error,omitempty"`
}

// BinaryManager handles detection, user-space installation, and safe headless execution of agent binaries.
type BinaryManager struct {
	mu          sync.RWMutex
	binDir      string
	versionMu   sync.Mutex
	versionSeen map[string]cachedVersion
	probing     map[string]chan struct{}
}

// cachedVersion remembers a harness `--version` reply for one exact file. The
// probe forks a real process, so repeating it on every catalog render made the
// provider list take seconds and pile up processes under concurrency.
type cachedVersion struct {
	version string
	size    int64
	modTime time.Time
}

var (
	binaryManagerMu      sync.Mutex
	defaultBinaryManager *BinaryManager
	binaryManagerHome    string
	processStartPath     = os.Getenv("PATH")
)

// DefaultBinaryManager returns the manager for the current user-space bin dir.
// Like the provider store it is resolved by path: a test that isolates HOME gets
// its own bin directory instead of the first root the process happened to see.
func DefaultBinaryManager() *BinaryManager {
	home := ConfigHome()
	binaryManagerMu.Lock()
	defer binaryManagerMu.Unlock()
	if defaultBinaryManager != nil && binaryManagerHome == home {
		return defaultBinaryManager
	}
	defaultBinaryManager = NewBinaryManager(filepath.Join(home, ".local", "bin"))
	binaryManagerHome = home
	return defaultBinaryManager
}

// NewBinaryManager creates a new BinaryManager with the specified user-space bin directory.
func NewBinaryManager(binDir ...string) *BinaryManager {
	dir := ""
	if len(binDir) > 0 && strings.TrimSpace(binDir[0]) != "" {
		dir = strings.TrimSpace(binDir[0])
	} else {
		dir = filepath.Join(ConfigHome(), ".local", "bin")
	}
	return &BinaryManager{
		binDir:      dir,
		versionSeen: map[string]cachedVersion{},
		probing:     map[string]chan struct{}{},
	}
}

// BinDir returns the configured user-space directory (e.g. ~/.local/bin).
func (m *BinaryManager) BinDir() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.binDir
}

// opencodeBootstrapMarker identifies the stand-in script that older Cuan builds
// wrote for opencode. It is not a real agent and must never be reported as one.
const opencodeBootstrapMarker = "(user-space headless)"

// IsRealAgentCLI reports whether an executable is a genuine agent CLI rather
// than the Cuan bootstrap stand-in that only echoes a prompt. A brain must run
// the real harness, so installs and detection refuse the stand-in.
func IsRealAgentCLI(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	// Only the head matters: the stand-in is a short shell script whose marker
	// sits in its first lines. Reading a whole harness binary (agy and opencode
	// are over 200 MB) on every catalog render cost roughly 160 ms per binary
	// and made the provider list unusably slow.
	f, err := os.Open(path)
	if err != nil {
		return true // not readable as text (e.g. a compiled binary): treat as real
	}
	defer f.Close()
	head := make([]byte, 64*1024)
	n, _ := io.ReadFull(f, head)
	head = head[:n]
	if bytes.IndexByte(head, 0) >= 0 {
		// Executable formats (ELF, Mach-O, PE) contain NUL bytes; a shell script
		// does not. Do not read further into a real agent binary.
		return true
	}
	return !bytes.Contains(head, []byte(opencodeBootstrapMarker))
}

// locateHarness finds a harness executable using the one search that both
// detection and launch must share. A brain is only ready if the launcher can
// start the same file; two different searches made OpenCode report installed
// from ~/.opencode/bin while the terminal launcher (PATH only) answered
// "Could not start the CLI".
func (m *BinaryManager) locateHarness(name string) (string, string) {
	name = strings.ToLower(strings.TrimSpace(name))
	if !IsSupportedHarness(name) {
		return "", "missing"
	}

	userBin := filepath.Join(m.BinDir(), name)
	if fi, err := os.Stat(userBin); err == nil && !fi.IsDir() && (fi.Mode()&0111 != 0) && IsRealAgentCLI(userBin) {
		return userBin, "user_local_bin"
	}
	if name == HarnessCodex {
		managedBin := filepath.Join(m.codexInstallDir(), "bin", name)
		if fi, err := os.Stat(managedBin); err == nil && fi.Mode().IsRegular() && fi.Mode().Perm()&0100 != 0 {
			return managedBin, "user_local_bin"
		}
		// Keep an already-installed managed Codex version usable after a
		// codexInstallVersion bump until the newer package is downloaded.
		if fallback := m.locateAnyManagedCodex(); fallback != "" {
			return fallback, "user_local_bin"
		}
	}

	defaultDir := filepath.Join(ConfigHome(), ".local", "bin")
	if m.BinDir() != defaultDir {
		return "", "missing"
	}

	// Fallback to system PATH lookup
	if path, err := exec.LookPath(name); err == nil && IsRealAgentCLI(path) {
		return path, "system_path"
	}

	// Check user-local directories under the active ConfigHome first; only fall
	// back to hardcoded host-wide paths when PATH has not been isolated/overridden
	// (e.g. by tests using t.Setenv("PATH", t.TempDir())).
	candidates := []string{
		filepath.Join(m.BinDir(), name),
		filepath.Join(ConfigHome(), ".opencode", "bin", name),
	}
	if os.Getenv("PATH") == processStartPath {
		candidates = append(candidates,
			"/home/dev/.local/bin/"+name,
			"/home/ubuntu/.local/bin/"+name,
			"/home/ubuntu/.opencode/bin/"+name,
			"/usr/local/bin/"+name,
			"/usr/bin/"+name,
		)
	}
	for _, c := range candidates {
		if fi, err := os.Stat(c); err == nil && !fi.IsDir() && (fi.Mode()&0111 != 0) && IsRealAgentCLI(c) {
			return c, "system_path"
		}
	}
	return "", "missing"
}

// ResolveHarnessExecutable returns the CLI path a brain launch should use, or
// "" when no real CLI is installed. Detection and launch share locateHarness so
// "CLI ready" in Settings means the terminal can actually start.
func ResolveHarnessExecutable(name string) string {
	path, _ := DefaultBinaryManager().locateHarness(name)
	return path
}

func (m *BinaryManager) locateAnyManagedCodex() string {
	entries, err := os.ReadDir(m.BinDir())
	if err != nil {
		return ""
	}
	best := ""
	bestVersion := ""
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), ".codex-") {
			continue
		}
		ver := strings.TrimPrefix(entry.Name(), ".codex-")
		if ver == "" || strings.HasPrefix(ver, "install-") {
			continue
		}
		candidate := filepath.Join(m.BinDir(), entry.Name(), "bin", HarnessCodex)
		fi, statErr := os.Stat(candidate)
		if statErr != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0100 == 0 {
			continue
		}
		if best == "" || ver > bestVersion {
			best = candidate
			bestVersion = ver
		}
	}
	return best
}

// DetectHarness inspects ~/.local/bin, system PATH and the installer's
// user-local directories for a harness binary.
func (m *BinaryManager) DetectHarness(harness string) HarnessBinaryStatus {
	name := strings.ToLower(strings.TrimSpace(harness))
	status := HarnessBinaryStatus{
		Name:          name,
		Installed:     false,
		Source:        "missing",
		LastCheckedAt: time.Now().UTC(),
	}

	path, source := m.locateHarness(name)
	if path == "" {
		return status
	}
	status.Installed = true
	status.Path = path
	status.Source = source
	status.Version = m.queryVersion(path, name)
	return status
}

// IsSupportedHarness reports whether a harness name has a detection/launch
// contract. CommandCode is a first-class harness: the terminal, the task runner
// and the inbox chat all run it, so detection must not treat it as unknown.
func IsSupportedHarness(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case HarnessClaude, HarnessCodex, HarnessAGY, HarnessGrok, HarnessOpenCode, HarnessCommandCode:
		return true
	default:
		return false
	}
}

// queryVersion reads `--version` once per exact binary file. The reply is
// cached by size and mtime, and concurrent callers share a single probe instead
// of each forking their own process: the catalog renders for every harness on
// each settings load, and a probe storm starved the server.
func (m *BinaryManager) queryVersion(path, name string) string {
	fi, statErr := os.Stat(path)
	if statErr != nil {
		return "unknown"
	}

	m.versionMu.Lock()
	if cached, ok := m.versionSeen[path]; ok && cached.size == fi.Size() && cached.modTime.Equal(fi.ModTime()) {
		m.versionMu.Unlock()
		return cached.version
	}
	if wait, ok := m.probing[path]; ok {
		m.versionMu.Unlock()
		<-wait
		m.versionMu.Lock()
		cached, ok := m.versionSeen[path]
		m.versionMu.Unlock()
		if ok && cached.size == fi.Size() && cached.modTime.Equal(fi.ModTime()) {
			return cached.version
		}
		return "unknown"
	}
	done := make(chan struct{})
	if m.probing == nil {
		m.probing = map[string]chan struct{}{}
	}
	m.probing[path] = done
	m.versionMu.Unlock()

	version := probeHarnessVersion(path)

	m.versionMu.Lock()
	if m.versionSeen == nil {
		m.versionSeen = map[string]cachedVersion{}
	}
	m.versionSeen[path] = cachedVersion{version: version, size: fi.Size(), modTime: fi.ModTime()}
	delete(m.probing, path)
	m.versionMu.Unlock()
	close(done)
	return version
}

func probeHarnessVersion(path string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, path, "--version")
	cmd.Stdin = nil
	out, err := cmd.CombinedOutput()
	if err == nil {
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		for _, line := range lines {
			if version := strings.TrimSpace(line); strings.HasPrefix(version, "codex-cli ") {
				return version
			}
		}
		if len(lines) > 0 && strings.TrimSpace(lines[0]) != "" {
			return strings.TrimSpace(lines[0])
		}
	}
	return "unknown"
}

// DetectAllHarnesses returns the statuses of all supported harness runners.
func (m *BinaryManager) DetectAllHarnesses() []HarnessBinaryStatus {
	harnesses := []string{HarnessClaude, HarnessCodex, HarnessGrok, HarnessOpenCode, HarnessAGY, HarnessCommandCode}
	results := make([]HarnessBinaryStatus, 0, len(harnesses))
	for _, h := range harnesses {
		results = append(results, m.DetectHarness(h))
	}
	return results
}

// InstallBinary performs an automated 1-click bootstrap of the harness into ~/.local/bin without root/sudo.
func (m *BinaryManager) InstallBinary(ctx context.Context, harness string) (*HarnessBinaryStatus, error) {
	name := strings.ToLower(strings.TrimSpace(harness))
	if !IsSupportedHarness(name) {
		return nil, fmt.Errorf("%w: %s", ErrUnsupportedHarness, harness)
	}

	if name == HarnessCodex {
		status, err := m.ensureCodexBinary(ctx)
		if err != nil {
			return nil, err
		}
		return &status, nil
	}

	if name == HarnessOpenCode {
		// Writing a stand-in script here would make a brain look connected while
		// it can never do real work, so install the official CLI instead.
		status, err := InstallOpenCodeBinary(ctx, 5*time.Minute)
		if err != nil {
			return nil, err
		}
		return &status, nil
	}

	if name == HarnessCommandCode {
		// CommandCode is the official npm CLI; install it into the user-space bin
		// so a server can provision the brain without an operator running the
		// vendor installer by hand.
		status, err := InstallCommandCodeBinary(ctx, 5*time.Minute)
		if err != nil {
			return nil, err
		}
		return &status, nil
	}

	// A stand-in script would make a brain look installed while it can never do
	// real work, so these harnesses are only installed from an official source.
	// Until then the installer must say so instead of faking a binary.
	return nil, fmt.Errorf("%w: %s has no verified installer in Cuan yet; install it with the vendor's official CLI installer and Cuan will detect it in %s or PATH", ErrUnsupportedHarness, name, m.BinDir())
}

func (m *BinaryManager) RunHeadless(ctx context.Context, req HeadlessRunRequest) (*HeadlessRunResult, error) {
	name := strings.ToLower(strings.TrimSpace(req.Harness))
	status := m.DetectHarness(name)
	if !status.Installed {
		return nil, fmt.Errorf("%w: %s is not installed in ~/.local/bin or PATH", ErrBinaryNotInstalled, name)
	}

	timeout := req.Timeout
	if timeout <= 0 {
		timeout = DefaultExecutionTimeout
	}

	execCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// Build non-interactive command arguments based on harness specifications
	var cmdArgs []string
	switch name {
	case HarnessAGY:
		cmdArgs = append(cmdArgs, "--print", req.Prompt)
	case HarnessClaude:
		cmdArgs = append(cmdArgs, "--print", req.Prompt)
	case HarnessCodex:
		cmdArgs = append(cmdArgs, "--batch", req.Prompt)
	case HarnessOpenCode:
		// OpenCode v2 runs a message with `opencode run <message>`.
		// --standalone: a private server per invocation, never the shared
		// per-HOME background service whose port race fails concurrent turns.
		cmdArgs = append(cmdArgs, "run", "--standalone", req.Prompt)
	case HarnessGrok:
		cmdArgs = append(cmdArgs, "--prompt", req.Prompt)
	case HarnessCommandCode:
		// CommandCode's non-interactive mode is `-p`, and it only writes files
		// when yolo is set explicitly: `--permission-mode yolo` alone still
		// blocks writes. Headless callers that want a read-only turn must pass
		// their own Args instead of relying on the default.
		cmdArgs = append(cmdArgs, "-p", req.Prompt, "--output-format", "text", "--no-session", "--trust", "--yolo")
	default:
		if len(req.Args) > 0 {
			cmdArgs = append(cmdArgs, req.Args...)
		} else {
			cmdArgs = append(cmdArgs, req.Prompt)
		}
	}
	if len(req.Args) > 0 {
		cmdArgs = append(cmdArgs, req.Args...)
	}

	cmd := exec.CommandContext(execCtx, status.Path, cmdArgs...)
	// Prevent interactive hanging by closing stdin
	cmd.Stdin = nil

	if req.WorkingDir != "" {
		cmd.Dir = req.WorkingDir
	}

	// Prepare environment without leaking sensitive secrets
	if len(req.Env) > 0 {
		cmd.Env = append(os.Environ(), SanitizeEnv(req.Env, req.Secrets)...)
	}

	// Process group isolation for safe termination
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process != nil && cmd.Process.Pid > 0 {
			return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		return nil
	}

	var stdoutBuf, stderrBuf bytes.Buffer
	cmd.Stdout = &stdoutBuf
	cmd.Stderr = &stderrBuf

	start := time.Now()
	err := cmd.Run()
	duration := time.Since(start)

	exitCode := 0
	if err != nil {
		if errors.Is(execCtx.Err(), context.DeadlineExceeded) {
			if cmd.Process != nil && cmd.Process.Pid > 0 {
				_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			}
			return &HeadlessRunResult{
				Harness:  name,
				Duration: duration,
				ExitCode: -1,
				Error:    ErrExecutionTimeout.Error(),
			}, ErrExecutionTimeout
		}

		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = -1
		}
	}

	output := stdoutBuf.String()
	if output == "" && stderrBuf.Len() > 0 {
		output = stderrBuf.String()
	}

	// Mask any accidental secrets in output
	maskedOutput := MaskSecrets(output, req.Secrets)

	errMsg := ""
	if err != nil {
		errMsg = MaskSecrets(err.Error(), req.Secrets)
	}

	return &HeadlessRunResult{
		Harness:      name,
		Output:       maskedOutput,
		ExitCode:     exitCode,
		Duration:     duration,
		FallbackUsed: false,
		Error:        errMsg,
	}, err
}

// ExecuteWithFallback runs the headless harness, falling back gracefully to BYOK mode if the binary is unavailable or fails.
func (m *BinaryManager) ExecuteWithFallback(
	ctx context.Context,
	req HeadlessRunRequest,
	byokClient AIProviderClient,
	byokKey string,
) (*HeadlessRunResult, error) {
	status := m.DetectHarness(req.Harness)

	// If binary is installed, attempt headless execution
	if status.Installed {
		res, err := m.RunHeadless(ctx, req)
		if err == nil {
			return res, nil
		}
		// If execution encountered non-timeout error and BYOK client is available, fallback
		if byokClient == nil {
			return res, err
		}
	}

	// Graceful fallback to Universal BYOK Provider
	if byokClient == nil {
		return nil, fmt.Errorf("%w: %s is not installed and no BYOK fallback provider available", ErrBinaryNotInstalled, req.Harness)
	}

	start := time.Now()
	byokReq := AIProviderRequest{
		Prompt: req.Prompt,
	}

	byokResp, err := byokClient.Generate(ctx, byokKey, byokReq)
	duration := time.Since(start)
	if err != nil {
		return &HeadlessRunResult{
			Harness:      req.Harness,
			Duration:     duration,
			ExitCode:     -1,
			FallbackUsed: true,
			Error:        fmt.Sprintf("BYOK fallback error: %v", err),
		}, fmt.Errorf("BYOK fallback failed: %w", err)
	}

	return &HeadlessRunResult{
		Harness:      req.Harness,
		Output:       byokResp.Content,
		ExitCode:     0,
		Duration:     duration,
		FallbackUsed: true,
	}, nil
}
