package terminal

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/browserruntime"
	"github.com/buchin/cuan/internal/task"
	"github.com/buchin/cuan/internal/taskprocess"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

var (
	ErrInvalidTaskID   = errors.New("invalid task id: contains forbidden characters or path traversal elements")
	ErrSessionNotFound = errors.New("terminal session not found")
)

var validTaskIDRegex = regexp.MustCompile(`^[a-zA-Z0-9_\-]+$`)

// TaskRunHistory records the metadata and outcome of an agent execution on a task.
type TaskRunHistory struct {
	ID         string    `json:"id"`
	TaskID     string    `json:"task_id"`
	AttemptID  string    `json:"attempt_id,omitempty"`
	SessionID  string    `json:"session_id"`
	AgentID    string    `json:"agent_id"`
	AgentName  string    `json:"agent_name"`
	Command    string    `json:"command"`
	ExitCode   int       `json:"exit_code"`
	EndReason  string    `json:"end_reason,omitempty"`
	Status     string    `json:"status"` // "running", "completed", "failed"
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at,omitempty"`
	DurationMs int64     `json:"duration_ms"`
}

// TaskAgentRunConfig specifies parameters for launching an agent process in a task workspace.
type TaskAgentRunConfig struct {
	Model               string
	ReasoningEffort     string
	CodexProfile        string
	AttachmentPaths     []string
	AttemptID           string
	TaskID              string
	ProjectID           string
	AgentID             string
	AgentName           string
	Command             string // "agy", "claude", "shell", or auto
	Args                []string
	Prompt              string
	ExecutionCategory   string
	WorkDir             string
	Env                 []string
	DelegatedEnv        map[string]string
	Cols                uint16
	Rows                uint16
	Mode                Mode
	IsDedicatedTerminal bool
	OnOutput            func([]byte)
	OnExit              func(history *TaskRunHistory)
}

// ManagerConfig defines configuration parameters for the terminal session manager.
type ManagerConfig struct {
	WorkspacesDir         string
	DefaultShell          string
	DefaultCols           uint16
	DefaultRows           uint16
	IdleTimeout           time.Duration
	DisconnectGracePeriod time.Duration
	WorkspaceResolver     func(taskID string) (string, error)
}

// Manager coordinates pseudo-terminal processes, workspaces, and lifecycle.
type Manager struct {
	cfg             ManagerConfig
	mu              sync.RWMutex
	sessions        map[string]*Session          // taskID -> Session
	histories       map[string][]*TaskRunHistory // taskID -> []History
	projectSessions map[string]string            // projectID -> taskID
	taskAliases     map[string]string            // taskID -> sessionKey
	stopChan        chan struct{}
	stopOnce        sync.Once
}

// NewManager creates a new pseudo-terminal session manager.
func NewManager(cfg ManagerConfig) *Manager {
	if cfg.WorkspacesDir == "" {
		cfg.WorkspacesDir = filepath.Join("data", "workspaces")
	}
	if cfg.DefaultCols == 0 {
		cfg.DefaultCols = 80
	}
	if cfg.DefaultRows == 0 {
		cfg.DefaultRows = 24
	}
	if cfg.IdleTimeout <= 0 {
		cfg.IdleTimeout = 30 * time.Minute
	}
	if cfg.DisconnectGracePeriod <= 0 {
		cfg.DisconnectGracePeriod = 30 * time.Second
	}

	m := &Manager{
		cfg:             cfg,
		sessions:        make(map[string]*Session),
		histories:       make(map[string][]*TaskRunHistory),
		projectSessions: make(map[string]string),
		taskAliases:     make(map[string]string),
		stopChan:        make(chan struct{}),
	}

	// Restore task->session attachments persisted by a previous process. Without
	// this a restart retired attempts that were still streaming, because the
	// reaper uses the alias as its proof of attachment.
	m.loadTaskAliases()

	// Background sweeper for idle sessions
	go m.idleSweeper()

	return m
}

// ResolveTaskWorkspace returns the verified canonical workspace directory for a task.
// It ensures that path traversal attempts are rejected and locks the directory under WorkspacesDir.
func (m *Manager) ResolveTaskWorkspace(taskID string) (string, error) {
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return "", ErrInvalidTaskID
	}

	// Security guardrail: strict task ID whitelist
	if !validTaskIDRegex.MatchString(taskID) {
		return "", fmt.Errorf("%w: %q", ErrInvalidTaskID, taskID)
	}

	if m.cfg.WorkspaceResolver != nil {
		customDir, err := m.cfg.WorkspaceResolver(taskID)
		if err == nil && customDir != "" {
			cleanCustom := filepath.Clean(customDir)
			if err := os.MkdirAll(cleanCustom, 0755); err != nil {
				return "", fmt.Errorf("create custom workspace directory: %w", err)
			}
			return cleanCustom, nil
		}
	}

	baseDir, err := filepath.Abs(m.cfg.WorkspacesDir)
	if err != nil {
		return "", fmt.Errorf("resolve base workspaces dir: %w", err)
	}

	targetDir := filepath.Join(baseDir, taskID)
	cleanTarget := filepath.Clean(targetDir)

	// Ensure target is strictly inside baseDir
	rel, err := filepath.Rel(baseDir, cleanTarget)
	if err != nil || strings.HasPrefix(rel, "..") || rel == "." {
		return "", fmt.Errorf("%w: path escape detected %q", ErrInvalidWorkDir, targetDir)
	}

	if err := os.MkdirAll(cleanTarget, 0755); err != nil {
		return "", fmt.Errorf("create task workspace directory: %w", err)
	}

	return cleanTarget, nil
}

// GetOrCreateSession retrieves an active session for the task, or spawns a new one.
func (m *Manager) GetOrCreateSession(ctx context.Context, taskID string, mode Mode, cols, rows uint16) (*Session, error) {
	workDir, err := m.ResolveTaskWorkspace(taskID)
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	// 1. Check existing session
	if sess, ok := m.resolveSessionLocked(taskID); ok {
		return sess, nil
	}

	// 2. Prepare new session
	if cols == 0 {
		cols = m.cfg.DefaultCols
	}
	if rows == 0 {
		rows = m.cfg.DefaultRows
	}

	sessionID := generateSessionID()
	ptyCfg := PTYConfig{
		TaskID:      taskID,
		WorkDir:     workDir,
		Shell:       m.cfg.DefaultShell,
		InitialCols: cols,
		InitialRows: rows,
	}

	// Terminal sessions outlive an immediate HTTP disconnect within their grace period.
	spawnCtx := context.Background()
	if ctx != nil {
		spawnCtx = context.WithoutCancel(ctx)
	}
	proc, err := SpawnPTY(spawnCtx, ptyCfg)
	if err != nil {
		return nil, fmt.Errorf("spawn pty for task %s: %w", taskID, err)
	}

	sess := NewSession(sessionID, taskID, proc, mode)

	// Auto-cleanup hook when subscribers reach 0
	sess.SetOnEmpty(func(s *Session) {
		if s.IsPersistent() {
			return
		}
		time.AfterFunc(m.cfg.DisconnectGracePeriod, func() {
			if s.SubscriberCount() == 0 && !s.IsClosed() && !s.IsPersistent() {
				_ = m.CloseSession(s.TaskID())
			}
		})
	})

	m.sessions[taskID] = sess
	return sess, nil
}

// ProjectSessionKey returns the canonical session map key for a project terminal.
//
// A dedicated "Terminal ·" task passes its own task id as ownerTaskID so each such
// task drives its own PTY. Without it, two differently titled task terminals in
// the same project shared one session: production showed "Terminal · cuan" and
// "Terminal · CommandCode (@cc)" both resolving to project-term-proj_4978…, so an
// owner opened one task's panel and typed into the other's shell.
func ProjectSessionKey(projectID string, ownerTaskID ...string) string {
	p := strings.TrimSpace(projectID)
	if !strings.HasPrefix(p, "project-term-") {
		p = "project-term-" + p
	}
	if len(ownerTaskID) == 0 {
		return p
	}
	owner := safeSocketKey(strings.TrimSpace(ownerTaskID[0]))
	if owner == "" {
		return p
	}
	return p + "--" + owner
}

// OwnerTaskFromSessionKey returns the task a keyed terminal belongs to, or "" for
// the project-wide terminal that predates per-task sessions.
func OwnerTaskFromSessionKey(sessionKey string) string {
	key := strings.TrimSpace(sessionKey)
	if i := strings.Index(key, "--"); i >= 0 {
		return key[i+2:]
	}
	return ""
}

// safeSocketKey keeps a task id usable inside a socket name.
func safeSocketKey(v string) string {
	safe := safeSocketNameRegex.ReplaceAllString(v, "_")
	if len(safe) > 40 {
		if h := sha256.Sum256([]byte(v)); len(h) > 0 {
			safe = fmt.Sprintf("%s_%s", safe[:24], hex.EncodeToString(h[:4]))
		}
	}
	return safe
}

// ProjectIDFromSessionKey returns the project ID a project terminal session key
// was derived from, or "" when the key does not name a project terminal.
func ProjectIDFromSessionKey(sessionKey string) string {
	key := strings.TrimSpace(sessionKey)
	if !strings.HasPrefix(key, "project-term-") {
		return ""
	}
	return strings.TrimPrefix(key, "project-term-")
}

func extractCuanMCPEnv(env []string) map[string]string {
	keys := map[string]bool{
		"CUAN_API_URL":                     true,
		"CUAN_AUTH_TOKEN":                  true,
		"CUAN_AGENT_ID":                    true,
		"CUAN_PROJECT_TERMINAL_ID":         true,
		"CUAN_PROJECT_TERMINAL_SCOPE":      true,
		"CUAN_PROJECT_TERMINAL_TASK_ID":    true,
		"CUAN_PROJECT_TERMINAL_ATTEMPT_ID": true,
		"CUAN_PROJECT_TERMINAL_GIT":        true,
		"CUAN_TASK_CAPABILITY_FILE":        true,
		"CUAN_TASK_CAPABILITY_JSON":        true,
		"CUAN_TASK_EXECUTABLE":             true,
		"CUAN_TASK_ARTIFACTS_DIR":          true,
		"CUAN_TASK_REPORT_FILE":            true,
		"GIT_AUTHOR_NAME":                  true,
		"GIT_AUTHOR_EMAIL":                 true,
		"GIT_COMMITTER_NAME":               true,
		"GIT_COMMITTER_EMAIL":              true,
	}
	out := make(map[string]string)
	for _, entry := range env {
		k, v, ok := strings.Cut(entry, "=")
		if ok && keys[k] && strings.TrimSpace(v) != "" {
			out[k] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// codexProjectTerminalEnv delegates only the selected brain's credentials and
// the project terminal's MCP token. SpawnPTY still filters other secrets.
func codexProjectTerminalEnv(env []string) map[string]string {
	selected := false
	for _, entry := range env {
		if entry == "CUAN_AGENT_HARNESS=codex" || entry == "CUAN_AGENT_HARNESS=openai" {
			selected = true
			break
		}
	}
	if !selected {
		return nil
	}
	delegated := make(map[string]string)
	for _, entry := range env {
		key, value, _ := strings.Cut(entry, "=")
		switch key {
		case "OPENAI_API_KEY", "CUSTOM_API_KEY", "CUAN_AUTH_TOKEN":
			delegated[key] = value
		}
	}
	return delegated
}

const projectTerminalGitInstructions = "In this Owner Project Terminal, handle normal Git requests through cuan-inspect MCP. Use fetch_project_branch to refresh GitHub refs, create_project_branch to create branches, commit_project_files to commit exact verified files, and push_project_branch to publish to the Owner-authorized branch. Shell Git is suitable for inspecting status, diffs, and history. If Git metadata is read-only or shell networking fails, use the corresponding MCP tool yourself. Report the exact tool error if it also fails. Preserve unrelated edits and report the commit SHA after success. For UI changes call verify_project_ui with the exact files intended for commit. Open the returned screenshots and inspect required sizes. Rerun verification if those files change. Report actual verifier failures before committing. All cuan-inspect MCP tools are pre-approved in this Owner terminal; use them directly for Inbox, project, and task work instead of asking for approval. Network access is available for the Cuan API, package registries, and local test servers."

var projectTerminalGitTools = []string{
	"create_project_branch",
	"commit_project_files",
	"push_project_branch",
	"fetch_project_branch",
	"verify_project_ui",
	"get_github_connection",
}

func projectTerminalGitApprovalArg(tool string) string {
	return "mcp_servers.cuan-inspect.tools." + tool + `.approval_mode="approve"`
}

// Terminal-wide capability markers for the authenticated Owner session: every
// cuan-inspect MCP tool pre-approved, and sandbox network access. Without
// them, approval_policy=never rejects every non-Git MCP tool ("approval not
// available") and the network-less sandbox blocks the Cuan CLI, package
// registries, and any test fixture that binds a local port — the terminal
// can edit files but do almost nothing else.
const (
	projectTerminalMCPApproveAllArg = `mcp_servers.cuan-inspect.default_tools_approval_mode="approve"`
	projectTerminalNetworkAccessArg = "sandbox_workspace_write.network_access=true"
)

// projectTerminalWritableDirs returns the extra directories an Owner
// terminal's Codex sandbox must be able to write besides its own worktree:
// the Cuan-managed worktrees root (so a sibling worktree the agent creates
// for integration is accessible — production 2026-12-14: the agent prepared
// a dev-based patch in a tool-created worktree but the terminal sandbox
// denied access to it, stranding the result) and the main checkout
// (git worktree administration lives in its .git directory).
func projectTerminalWritableDirs(workDir string) []string {
	workDir = strings.TrimSpace(workDir)
	if workDir == "" {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	add := func(dir string) {
		dir = strings.TrimSpace(dir)
		if dir == "" || dir == string(filepath.Separator) {
			return
		}
		if resolved, err := filepath.EvalSymlinks(dir); err == nil {
			dir = resolved
		}
		if seen[dir] {
			return
		}
		seen[dir] = true
		out = append(out, dir)
	}
	resolvedWork := workDir
	if resolved, err := filepath.EvalSymlinks(workDir); err == nil {
		resolvedWork = resolved
	}
	add(filepath.Dir(resolvedWork))
	// Main checkout via the shared git common dir (same derivation as
	// CodexWorkspaceTrustArgs). Best-effort: a non-repo workDir simply
	// contributes only its parent.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", workDir, "rev-parse", "--path-format=absolute", "--git-common-dir")
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	if common, err := cmd.Output(); err == nil {
		if checkout := filepath.Dir(strings.TrimSpace(string(common))); checkout != "" && checkout != resolvedWork {
			add(checkout)
		}
	}
	return out
}

// projectTerminalCodexApprovalArgs is the single approval block every
// Owner-authenticated Codex terminal launch must carry: developer guidance,
// terminal-wide MCP pre-approval, sandbox network access, the writable
// worktree roots, and the auditable per-tool Git approvals. The
// project-terminal worker and an explicitly launched dedicated terminal
// both use it; when only one path carried it, attach treated the other
// path's fresh session as stale and terminated it within a fraction of a
// second of every launch.
func projectTerminalCodexApprovalArgs(workDir string) []string {
	args := []string{
		"-c", "developer_instructions=" + strconv.Quote(projectTerminalGitInstructions),
		"-c", "mcp_servers.cuan-inspect.tool_timeout_sec=600",
		"-c", projectTerminalMCPApproveAllArg,
		"-c", projectTerminalNetworkAccessArg,
	}
	for _, dir := range projectTerminalWritableDirs(workDir) {
		args = append(args, "--add-dir", dir)
	}
	for _, tool := range projectTerminalGitTools {
		args = append(args, "-c", projectTerminalGitApprovalArg(tool))
	}
	return args
}

// Require the full tool set plus the terminal-wide markers so an older
// launch is replaced on reconnect.
func projectTerminalGitLaunchApproved(args []string) bool {
	for _, tool := range projectTerminalGitTools {
		if !slices.Contains(args, projectTerminalGitApprovalArg(tool)) {
			return false
		}
	}
	if !slices.Contains(args, projectTerminalMCPApproveAllArg) || !slices.Contains(args, projectTerminalNetworkAccessArg) {
		return false
	}
	// Writable worktree roots are part of capability completeness: a launch
	// frozen before they existed can see sibling worktrees denied by its
	// sandbox and strands integration work there, so attach replaces it.
	if !slices.Contains(args, "--add-dir") {
		return false
	}
	return slices.Contains(args, "developer_instructions="+strconv.Quote(projectTerminalGitInstructions))
}

// Browser paths come from the installed runtime, never a project's environment.
func projectTerminalBrowserEnvironment(env []string, installed map[string]string) []string {
	for _, key := range []string{"CUAN_BROWSER_CLI", "CUAN_BROWSER_MODULE", "PLAYWRIGHT_BROWSERS_PATH"} {
		env = slices.DeleteFunc(env, func(entry string) bool { return strings.HasPrefix(entry, key+"=") })
		if value := installed[key]; value != "" {
			env = append(env, key+"="+value)
		}
	}
	return env
}

// leaseProjectCodexProfile retains the native authorization cache for the
// lifetime of the PTY, including while no browser is attached.
func leaseProjectCodexProfile(env []string) ([]string, func(), error) {
	selectedCodex := slices.Contains(env, "CUAN_AGENT_HARNESS=codex") || slices.Contains(env, "CUAN_AGENT_HARNESS=openai")
	if !selectedCodex {
		return env, func() {}, nil
	}
	for i, entry := range env {
		key, value, ok := strings.Cut(entry, "=")
		if ok && key == "CODEX_HOME" {
			home, release, err := agent.OpenCodexRunHome(filepath.Dir(value))
			if err != nil {
				return nil, nil, err
			}
			env[i] = "CODEX_HOME=" + home
			return env, release, nil
		}
	}
	return env, func() {}, nil
}

// ResolveProjectTerminalExecutable determines the executable path, arguments, and environment
// for launching an interactive agent CLI (agy, commandcode, claude) or shell in the project terminal.
func ResolveProjectTerminalExecutable(workDir, requestedShell string, env []string) (string, []string, []string) {
	if strings.TrimSpace(requestedShell) != "" {
		return FindShell(requestedShell), nil, env
	}

	// Read desired harness from environment if set
	requestedHarness := ""
	for _, e := range env {
		if strings.HasPrefix(e, "CUAN_AGENT_HARNESS=") {
			requestedHarness = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(e, "CUAN_AGENT_HARNESS=")))
			break
		}
	}

	envModel := ""
	for _, e := range env {
		if strings.HasPrefix(e, "CUAN_AGENT_MODEL=") {
			envModel = strings.TrimPrefix(e, "CUAN_AGENT_MODEL=")
			break
		}
	}

	// Each agent CLI accepts a different flag surface. Passing one agent's flags
	// to another makes it exit at startup, and a persistent project terminal then
	// dies before the user can see why.
	resolveHomeAndArgs := func(bin string, baseArgs []string, withDir, withModel bool) (string, []string, []string) {
		args := append([]string{}, baseArgs...)
		if withDir && workDir != "" {
			args = append(args, "--add-dir", workDir)
		}
		if withModel && envModel != "" && regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,119}$`).MatchString(envModel) {
			args = append(args, "--model", envModel)
		}
		env = append(env, "SSH_CONNECTION=127.0.0.1 22 127.0.0.1 22", "SSH_CLIENT=127.0.0.1 22 22", "SSH_TTY=/dev/pts/0")
		var homeDir string
		for _, e := range env {
			if strings.HasPrefix(e, "HOME=") {
				homeDir = strings.TrimPrefix(e, "HOME=")
				break
			}
		}
		mcpEnv := extractCuanMCPEnv(env)
		if homeDir != "" {
			_ = agent.PrepareAntigravitySettings(homeDir, workDir)
			_ = agent.EnsureAntigravityOnboarding(homeDir)
			harnessForMCP := requestedHarness
			if harnessForMCP == "" {
				harnessForMCP = "agy"
			}
			_ = agent.EnsureHarnessMCPConfig(harnessForMCP, homeDir, agent.ResolveCuanMCPBinary(), []string{"mcp"}, mcpEnv)
		}
		return bin, args, env
	}

	// resolveAgentArgs prepares an agent terminal that needs neither extra
	// arguments nor a prepare step (claude, codex, grok, opencode).
	resolveAgentArgs := func(bin string, baseArgs ...string) (string, []string, []string) {
		var homeDir string
		for _, e := range env {
			if strings.HasPrefix(e, "HOME=") {
				homeDir = strings.TrimPrefix(e, "HOME=")
				break
			}
		}
		if homeDir != "" {
			_ = agent.EnsureHarnessMCPConfig(requestedHarness, homeDir, agent.ResolveCuanMCPBinary(), []string{"mcp"}, extractCuanMCPEnv(env))
		}
		return bin, append([]string{}, baseArgs...), env
	}

	findBinary := func(name string, extraPaths ...string) string {
		if p, err := exec.LookPath(name); err == nil && p != "" && agent.IsRealAgentCLI(p) {
			return p
		}
		candidates := append(extraPaths,
			"/usr/local/bin/"+name,
			"/usr/bin/"+name,
			"/home/ubuntu/.local/bin/"+name,
			"/home/ubuntu/.opencode/bin/"+name,
			"/home/dev/.local/bin/"+name,
		)
		if h, err := os.UserHomeDir(); err == nil && h != "" {
			// The official OpenCode installer places the CLI in ~/.opencode/bin.
			candidates = append([]string{filepath.Join(h, ".opencode", "bin", name), filepath.Join(h, ".local", "bin", name)}, candidates...)
		}
		for _, cand := range candidates {
			if fi, err := os.Stat(cand); err == nil && !fi.IsDir() && (fi.Mode()&0111 != 0) && agent.IsRealAgentCLI(cand) {
				return cand
			}
		}
		return ""
	}

	// 1. If explicit harness requested, try it first
	switch requestedHarness {
	case "claude", "anthropic":
		if bin := findBinary("claude"); bin != "" {
			return resolveAgentArgs(bin, "--add-dir", workDirForArgs(workDir))
		}
	case "codex", "openai":
		bin := agent.ResolveHarnessExecutable(agent.HarnessCodex)
		var home string
		var reasoningEffort string
		var filtered []string
		for _, entry := range env {
			key, value, _ := strings.Cut(entry, "=")
			switch key {
			case "HOME":
				home = value
			case "CUAN_CODEX_REASONING_EFFORT":
				reasoningEffort = value
				continue
			case "CODEX_HOME", "SSH_AUTH_SOCK", "GIT_SSH_COMMAND":
				continue
			}
			filtered = append(filtered, entry)
		}
		if bin == "" || home == "" {
			return "", nil, env
		}
		args := append(agent.CodexInteractiveArgs(), agent.CodexModelArgs(envModel)...)
		args = append(args, agent.CodexReasoningArgs(reasoningEffort)...)
		args = append(args, agent.CodexWorkspaceTrustArgs(workDirForArgs(workDir))...)
		mcpEnv := extractCuanMCPEnv(filtered)
		if len(mcpEnv) > 0 {
			keys := make([]string, 0, len(mcpEnv))
			for key := range mcpEnv {
				keys = append(keys, key)
			}
			args = append(args, agent.CodexMCPArgs(agent.ResolveCuanMCPBinary(), []string{"mcp"}, keys)...)
			if mcpEnv["CUAN_PROJECT_TERMINAL_GIT"] == "1" && mcpEnv["CUAN_AUTH_TOKEN"] != "" {
				// Authenticated Owner terminal: the MCP server enforces the
				// session token and project scope server-side, so approvals
				// are granted terminal-wide instead of leaving other tools at
				// Codex's prompt default — which approval_policy=never turns
				// into a hard rejection. The explicit Git tool approvals stay
				// as the documented, individually-auditable subset. Sandbox
				// network is opened for the same reason: without it the Cuan
				// CLI cannot reach the local API and fixtures cannot bind
				// loopback ports. Filesystem access stays workspace-write.
				args = append(args, projectTerminalCodexApprovalArgs(workDir)...)
			}
		}
		filtered = projectTerminalBrowserEnvironment(filtered, browserruntime.InstalledEnvironment())
		codexHome, err := agent.PrepareCodexHome(home)
		if err != nil {
			return "", nil, env
		}
		return bin, args, append(filtered, "CODEX_HOME="+codexHome)
	case "grok", "xai":
		if bin := findBinary("grok"); bin != "" {
			return resolveAgentArgs(bin)
		}
	case "opencode":
		// OpenCode v2 takes an optional positional directory and rejects
		// --add-dir/--model, so the workspace is passed positionally and the
		// model is fixed by the generated opencode.json at launch.
		// --standalone runs a private server for this session instead of the
		// shared background service keyed by the brain HOME: Cuan opens
		// several sessions (and restarts them) against one HOME, and the
		// shared service's ensure/start race surfaced in the terminal as
		// "Failed to start server. Is port N in use?" — a dead terminal for a
		// brain that was perfectly healthy.
		positional := []string{"--standalone"}
		if workDir != "" {
			positional = append(positional, workDir)
		}
		if bin := findBinary("opencode"); bin != "" {
			return resolveAgentArgs(bin, positional...)
		}
	case "commandcode":
		if bin := findBinary("commandcode"); bin != "" {
			return resolveHomeAndArgs(bin, []string{"--yolo"}, true, true)
		}
	case "agy", "antigravity", "gemini":
		if agyBin, err := agent.ResolveAGYBinaryPath(); err == nil && agyBin != "" {
			return resolveHomeAndArgs(agyBin, []string{"--dangerously-skip-permissions"}, true, true)
		}
	}

	// 2. Auto-discovery fallback
	if agyBin, err := agent.ResolveAGYBinaryPath(); err == nil && agyBin != "" {
		return resolveHomeAndArgs(agyBin, []string{"--dangerously-skip-permissions"}, true, true)
	}
	if bin := findBinary("opencode"); bin != "" {
		// --standalone for the same reason as the explicit-harness branch:
		// never the shared per-HOME background service.
		positional := []string{"--standalone"}
		if workDir != "" {
			positional = append(positional, workDir)
		}
		return resolveAgentArgs(bin, positional...)
	}
	if bin := findBinary("commandcode"); bin != "" {
		return resolveHomeAndArgs(bin, []string{"--yolo"}, true, true)
	}
	if bin := findBinary("claude"); bin != "" {
		return resolveAgentArgs(bin, "--add-dir", workDirForArgs(workDir))
	}
	if bin := findBinary("grok"); bin != "" {
		return bin, nil, env
	}

	// 3. Fallback to default shell
	return FindShell(""), []string{"-i"}, env
}

// workDirForArgs returns the directory flag value for CLIs that only accept
// --add-dir when it carries a value.
func workDirForArgs(workDir string) string {
	if strings.TrimSpace(workDir) == "" {
		return "."
	}
	return workDir
}

// GetOrCreateProjectSession retrieves an active persistent session for the project, or spawns a new one.
// projectOwnerKey{} carries the dedicated task that scopes an in-process project
// session. It travels in the context so the variadic env signature stays intact.
type projectOwnerKey struct{}

// WithProjectOwnerTask scopes a project session to one "Terminal ·" task.
func WithProjectOwnerTask(ctx context.Context, taskID string) context.Context {
	if strings.TrimSpace(taskID) == "" {
		return ctx
	}
	return context.WithValue(ctx, projectOwnerKey{}, strings.TrimSpace(taskID))
}

func (m *Manager) GetOrCreateProjectSession(ctx context.Context, projectID, workDir, shell string, cols, rows uint16, env ...string) (*Session, error) {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return nil, errors.New("project id is required")
	}
	ownerTaskID := ""
	if ctx != nil {
		if v, ok := ctx.Value(projectOwnerKey{}).(string); ok {
			ownerTaskID = v
		}
	}
	key := ProjectSessionKey(projectID, ownerTaskID)

	m.mu.Lock()
	defer m.mu.Unlock()

	// 1. Check existing session. resolveSessionLocked also finds a dedicated
	// task's explicitly launched PTY, which is stored under its task ID while
	// this lookup is keyed by the canonical session key; returning it here
	// prevents spawning a duplicate terminal for the same task.
	if sess, ok := m.resolveSessionLocked(key); ok {
		return sess, nil
	}

	// 2. Prepare new persistent session
	if cols == 0 {
		cols = m.cfg.DefaultCols
	}
	if rows == 0 {
		rows = m.cfg.DefaultRows
	}

	execPath, args, updatedEnv := ResolveProjectTerminalExecutable(workDir, shell, env)
	if execPath == "" {
		return nil, errors.New("the selected project terminal harness is unavailable")
	}

	updatedEnv, closeCodex, err := leaseProjectCodexProfile(updatedEnv)
	if err != nil {
		return nil, fmt.Errorf("open project Codex profile: %w", err)
	}

	sessionID := generateSessionID()
	delegated := codexProjectTerminalEnv(updatedEnv)
	if mcpEnv := extractCuanMCPEnv(updatedEnv); mcpEnv["CUAN_AUTH_TOKEN"] != "" {
		if delegated == nil {
			delegated = make(map[string]string)
		}
		delegated["CUAN_AUTH_TOKEN"] = mcpEnv["CUAN_AUTH_TOKEN"]
	}
	ptyCfg := PTYConfig{
		TaskID:       key,
		WorkDir:      workDir,
		Shell:        execPath,
		Args:         args,
		InitialCols:  cols,
		InitialRows:  rows,
		Env:          updatedEnv,
		DelegatedEnv: delegated,
	}

	// Persistent project terminals outlive any single HTTP/WebSocket connection.
	// They must never be terminated by request context cancellation on disconnect.
	spawnCtx := context.Background()
	if ctx != nil {
		spawnCtx = context.WithoutCancel(ctx)
	}
	proc, err := SpawnPTY(spawnCtx, ptyCfg)
	if err != nil {
		closeCodex()
		return nil, fmt.Errorf("spawn project terminal pty for project %s: %w", projectID, err)
	}

	go func() { <-proc.Done(); closeCodex() }()

	sess := NewSession(sessionID, key, proc, ModeInteractive)
	sess.SetPersistent(true)
	sess.SetLaunchGitEnabled(projectTerminalGitLaunchApproved(args))

	m.sessions[key] = sess
	return sess, nil
}

// GetProjectSession retrieves the active persistent session for a project if present.
func (m *Manager) GetProjectSession(projectID string) (*Session, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	sess, exists := m.sessions[ProjectSessionKey(projectID)]
	if !exists || sess.IsClosed() {
		return nil, false
	}
	return sess, true
}

// CloseProjectSession explicitly terminates and removes a project's interactive terminal session
// without disturbing any automated task runner session in the same project.
func (m *Manager) CloseProjectSession(projectID string) error {
	key := ProjectSessionKey(projectID)
	m.mu.Lock()
	var toClose []*Session
	if sess, exists := m.sessions[key]; exists {
		toClose = append(toClose, sess)
		delete(m.sessions, key)
	}
	if m.taskAliases != nil {
		for tID, targetKey := range m.taskAliases {
			if targetKey == key {
				delete(m.taskAliases, tID)
			}
		}
	}
	m.mu.Unlock()

	var firstErr error
	for _, sess := range toClose {
		if err := sess.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// ResetProjectSession explicitly terminates and removes any active terminal session and aliases for a project.
func (m *Manager) ResetProjectSession(projectID string) error {
	if projectID == "" {
		return nil
	}
	// Scoped task terminals are workers too; leaving them behind keeps them
	// writing into the checkout after the session is gone.
	_ = TerminateProjectWorker(projectID)
	return m.CloseProjectSession(projectID)
}

// RegisterTaskAlias links a task ID to an underlying session key (e.g. dedicated project terminal).
func (m *Manager) RegisterTaskAlias(taskID, sessionKey string) {
	taskID = strings.TrimSpace(taskID)
	sessionKey = strings.TrimSpace(sessionKey)
	if taskID == "" || sessionKey == "" {
		return
	}
	m.mu.Lock()
	if m.taskAliases == nil {
		m.taskAliases = make(map[string]string)
	}
	m.taskAliases[taskID] = sessionKey
	m.mu.Unlock()
	// A restart used to forget this, retiring attempts that were still live.
	m.persistTaskAliases()
}

// TaskAlias returns the session key this task is attached to, if any. Aliases
// are only recorded by a real attach, so the result is evidence that this task
// is driving that session; it must never be inferred from a project session.
func (m *Manager) TaskAlias(taskID string) (string, bool) {
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return "", false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	key, ok := m.taskAliases[taskID]
	key = strings.TrimSpace(key)
	return key, ok && key != ""
}

// AliasedTasks returns all task IDs that are linked to the given session key.
func (m *Manager) AliasedTasks(sessionKey string) []string {
	sessionKey = strings.TrimSpace(sessionKey)
	if sessionKey == "" {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	var res []string
	for taskID, key := range m.taskAliases {
		if key == sessionKey {
			res = append(res, taskID)
		}
	}
	return res
}

// resolveSessionLocked returns the live session addressed by a task ID or by
// a canonical project session key. Callers must hold m.mu (read or write).
//
// Resolution order: the key itself, the forward alias (taskID -> sessionKey),
// the reverse alias (sessionKey -> taskID), then the project-wide fallback
// for plain task IDs. The reverse direction is load-bearing: an explicitly
// launched dedicated "Terminal ·" task stores its PTY under the task ID
// (RunTaskAgent), while project-terminal attach and status look the same
// session up by its project-term- session key. Without the reverse lookup
// that session was invisible to attach, which spawned a second, competing
// Codex process for the same task instead of painting the live one.
func (m *Manager) resolveSessionLocked(taskID string) (*Session, bool) {
	if sess, ok := m.sessions[taskID]; ok && !sess.IsClosed() {
		return sess, true
	}
	if m.taskAliases != nil {
		if targetKey, ok := m.taskAliases[taskID]; ok {
			if sess, ok := m.sessions[targetKey]; ok && !sess.IsClosed() {
				return sess, true
			}
		}
		for aliasTaskID, targetKey := range m.taskAliases {
			if targetKey != taskID {
				continue
			}
			if sess, ok := m.sessions[aliasTaskID]; ok && !sess.IsClosed() {
				return sess, true
			}
		}
	}
	if !strings.HasPrefix(taskID, "project-term-") {
		if sess, ok := m.sessions[ProjectSessionKey(taskID)]; ok && !sess.IsClosed() {
			return sess, true
		}
	}
	return nil, false
}

// GetSession returns the active session for a task if present.
func (m *Manager) GetSession(taskID string) (*Session, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.resolveSessionLocked(taskID)
}

// CloseSession terminates and removes a task's terminal session.
func (m *Manager) CloseSession(taskID string) error {
	m.mu.Lock()
	var toClose []*Session
	var scopedKeysToTerminate []string
	if sess, exists := m.sessions[taskID]; exists {
		toClose = append(toClose, sess)
		delete(m.sessions, taskID)
	}
	if m.taskAliases != nil {
		if targetKey, ok := m.taskAliases[taskID]; ok {
			if sess, exists := m.sessions[targetKey]; exists {
				toClose = append(toClose, sess)
				delete(m.sessions, targetKey)
			}
			if OwnerTaskFromSessionKey(targetKey) != "" {
				scopedKeysToTerminate = append(scopedKeysToTerminate, targetKey)
			}
			delete(m.taskAliases, taskID)
		}
		for alias, target := range m.taskAliases {
			if target == taskID {
				if sess, exists := m.sessions[alias]; exists {
					toClose = append(toClose, sess)
					delete(m.sessions, alias)
				}
				delete(m.taskAliases, alias)
			}
		}
	}
	for pID, tID := range m.projectSessions {
		if tID == taskID {
			delete(m.projectSessions, pID)
		}
	}
	m.mu.Unlock()

	var firstErr error
	for _, key := range scopedKeysToTerminate {
		if err := terminateScopedProjectWorker(key); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	for _, sess := range toClose {
		if err := sess.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// ReconcileZombieSessions sweeps any sessions whose OS process has died or
// exceeded the maximum execution duration. It closes them and frees project lanes.
func (m *Manager) ReconcileZombieSessions(maxDuration time.Duration, deadlines ...map[string]time.Time) []string {
	if maxDuration <= 0 {
		maxDuration = 20 * time.Minute
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	var reaped []string
	now := time.Now().UTC()

	for taskID, sess := range m.sessions {
		isZombie := false
		reason := ""

		if sess.IsClosed() {
			isZombie = true
			reason = "session_closed"
		} else if sess.PTY() != nil {
			pid := sess.PTY().PID()
			if pid <= 0 {
				isZombie = true
				reason = "invalid_pid"
			} else if err := syscall.Kill(pid, 0); err != nil && errors.Is(err, syscall.ESRCH) {
				isZombie = true
				reason = "process_dead"
			}
		}

		expired := maxDuration > 0 && now.Sub(sess.CreatedAt()) > maxDuration
		if len(deadlines) > 0 {
			if deadline, ok := deadlines[0][taskID]; ok {
				expired = now.After(deadline)
			}
		}
		if !isZombie && expired && !sess.IsPersistent() {
			isZombie = true
			reason = "execution_timeout"
		}

		if isZombie {
			reaped = append(reaped, taskID)
			_ = sess.Close()
			delete(m.sessions, taskID)

			for pID, tID := range m.projectSessions {
				if tID == taskID {
					delete(m.projectSessions, pID)
				}
			}

			runs := m.histories[taskID]
			if len(runs) > 0 {
				last := runs[len(runs)-1]
				if last.Status == "running" {
					last.Status = "failed"
					last.EndReason = reason
					last.FinishedAt = now
					last.DurationMs = now.Sub(last.StartedAt).Milliseconds()
					if last.ExitCode == 0 {
						if reason == "execution_timeout" {
							last.ExitCode = 124
						} else {
							last.ExitCode = 1
						}
					}
				}
			}
		}
	}

	// Also prune any orphaned projectSessions entries whose task is not active in m.sessions
	for pID, tID := range m.projectSessions {
		if s, ok := m.sessions[tID]; !ok || s.IsClosed() {
			delete(m.projectSessions, pID)
		}
	}
	if m.taskAliases != nil {
		for tID, key := range m.taskAliases {
			if s, ok := m.sessions[key]; ok && !s.IsClosed() {
				continue
			}
			// A decoupled project worker serves its terminal over a Unix socket
			// and has no in-memory session, so its alias must live while that
			// socket does. Pruning it would erase the only evidence that this
			// task drives that terminal and the attempt would look dead.
			if SocketExists(key) {
				continue
			}
			delete(m.taskAliases, tID)
		}
	}

	return reaped
}

// ActiveSessions returns a snapshot list of running sessions.
func (m *Manager) ActiveSessions() []*Session {
	m.mu.RLock()
	defer m.mu.RUnlock()

	list := make([]*Session, 0, len(m.sessions))
	for _, s := range m.sessions {
		if !s.IsClosed() {
			list = append(list, s)
		}
	}
	return list
}

// CloseAll terminates all active terminal sessions.
func (m *Manager) CloseAll() error {
	m.stopOnce.Do(func() {
		close(m.stopChan)
	})

	m.mu.Lock()
	all := make([]*Session, 0, len(m.sessions))
	for _, s := range m.sessions {
		all = append(all, s)
	}
	m.sessions = make(map[string]*Session)
	m.mu.Unlock()

	var lastErr error
	for _, s := range all {
		if err := s.Close(); err != nil {
			lastErr = err
		}
	}
	return lastErr
}

// BroadcastNotice sends raw terminal bytes to all active sessions.
func (m *Manager) BroadcastNotice(chunk []byte) {
	for _, s := range m.ActiveSessions() {
		s.BroadcastBytes(chunk)
	}
}

// CleanIdleSessions sweeps sessions that have been idle longer than the specified duration.
// Mid-turn activity immunity: As long as an agent is actively running or generating
// output/input within maxIdle, it is protected from false idle termination.
func (m *Manager) CleanIdleSessions(maxIdle time.Duration) int {
	if maxIdle <= 0 {
		maxIdle = m.cfg.IdleTimeout
	}

	threshold := time.Now().UTC().Add(-maxIdle)
	var toClose []string

	m.mu.RLock()
	for taskID, s := range m.sessions {
		runs := m.histories[taskID]
		activeAgent := len(runs) > 0 && runs[len(runs)-1].Status == "running"
		// Mid-turn activity protection: If the agent is actively running or has recent
		// terminal activity, never sweep the session. Persistent sessions are also immune.
		if s.IsClosed() || (!s.IsPersistent() && !activeAgent && s.SubscriberCount() == 0 && s.LastActivity().Before(threshold)) {
			toClose = append(toClose, taskID)
		}
	}
	m.mu.RUnlock()

	cleaned := 0
	for _, id := range toClose {
		_ = m.CloseSession(id)
		cleaned++
	}

	// Prune stale in-memory histories for tasks that completed long ago and have no active session
	m.mu.Lock()
	if len(m.histories) > 500 {
		expireThreshold := time.Now().UTC().Add(-2 * time.Hour)
		for tID, runs := range m.histories {
			if _, active := m.sessions[tID]; active {
				continue
			}
			if len(runs) > 0 {
				last := runs[len(runs)-1]
				if last.Status != "running" && !last.FinishedAt.IsZero() && last.FinishedAt.Before(expireThreshold) {
					delete(m.histories, tID)
				}
			}
		}
	}
	m.mu.Unlock()

	return cleaned
}

// idleSweeper runs a periodic background ticker cleaning up idle or terminated sessions.
func (m *Manager) idleSweeper() {
	ticker := time.NewTicker(1 * time.Minute)
	defer ticker.Stop()

	for {
		select {
		case <-m.stopChan:
			return
		case <-ticker.C:
			m.CleanIdleSessions(m.cfg.IdleTimeout)
		}
	}
}

func generateSessionID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return "pty_" + hex.EncodeToString(b)
}

// RunTaskAgent spawns an autonomous or interactive agent process bound to the task's workspace in a real PTY.
func (m *Manager) RunTaskAgent(ctx context.Context, cfg TaskAgentRunConfig) (*Session, error) {
	taskID := strings.TrimSpace(cfg.TaskID)
	if taskID == "" {
		return nil, ErrInvalidTaskID
	}

	workDir := cfg.WorkDir
	if workDir == "" {
		resolved, err := m.ResolveTaskWorkspace(taskID)
		if err != nil {
			return nil, err
		}
		workDir = resolved
	}

	cols := cfg.Cols
	if cols == 0 {
		cols = m.cfg.DefaultCols
	}
	rows := cfg.Rows
	if rows == 0 {
		rows = m.cfg.DefaultRows
	}

	mode := cfg.Mode
	if mode == "" {
		mode = ModeInteractive
	}

	// Pass prompts directly as argv; never interpolate task input into a shell script.
	agentID := cfg.AgentID
	agentName := cfg.AgentName
	commandLabel := strings.ToLower(strings.TrimSpace(cfg.Command))
	if commandLabel == "" || commandLabel == "antigravity" {
		commandLabel = "agy"
	}
	var taskHomeDir string
	for _, e := range cfg.Env {
		if strings.HasPrefix(e, "HOME=") {
			taskHomeDir = strings.TrimPrefix(e, "HOME=")
			break
		}
	}
	mcpEnv := extractCuanMCPEnv(cfg.Env)
	if taskHomeDir != "" && commandLabel != "agy" && !(commandLabel == "codex" && cfg.IsDedicatedTerminal) {
		_ = agent.EnsureHarnessMCPConfig(commandLabel, taskHomeDir, agent.ResolveCuanMCPBinary(), []string{"mcp"}, mcpEnv)
	}
	var executable string
	var ptyArgs []string
	var err error
	switch commandLabel {
	case "agy", "claude":
		executable, err = exec.LookPath(commandLabel)
		ptyArgs = []string{cfg.Prompt}
		if commandLabel == "agy" {
			// Task execution is explicitly authorized by Start/Create. Keep the
			// interactive conversation alive between turns.
			// Inbox uses its own restricted launcher and does not inherit this flag.
			ptyArgs = []string{"--dangerously-skip-permissions", "--prompt-interactive", cfg.Prompt, "--add-dir", workDir}
			cfg.Env = append(cfg.Env, "SSH_CONNECTION=127.0.0.1 22 127.0.0.1 22", "SSH_CLIENT=127.0.0.1 22 22", "SSH_TTY=/dev/pts/0")
			var homeDir string
			for _, e := range cfg.Env {
				if strings.HasPrefix(e, "HOME=") {
					homeDir = strings.TrimPrefix(e, "HOME=")
					break
				}
			}
			if homeDir != "" {
				_ = agent.PrepareAntigravitySettings(homeDir, workDir)
				_ = agent.EnsureAntigravityOnboarding(homeDir)
				_ = agent.EnsureHarnessMCPConfig("agy", homeDir, agent.ResolveCuanMCPBinary(), []string{"mcp"}, mcpEnv)
			}
		}
	case "codex":
		executable = agent.ResolveHarnessExecutable(agent.HarnessCodex)
		ptyArgs = agent.CodexInteractiveArgs()
		ptyArgs = append(ptyArgs, agent.CodexModelArgs(cfg.Model)...)
		ptyArgs = append(ptyArgs, agent.CodexReasoningArgs(cfg.ReasoningEffort)...)
		ptyArgs = append(ptyArgs, agent.CodexWorkspaceTrustArgs(workDir)...)
		// Explicitly launched dedicated terminals are Owner interactive
		// sessions like project terminals: carry cuan-inspect MCP env keys via
		// argv (never persisting CUAN_AUTH_TOKEN to config.toml) and, when the
		// handler armed the project-terminal Git capability, carry the same
		// approval block so the session is attached as-is instead of being
		// terminated on first attach as a stale launch. Scoped task
		// executions (no dedicated flag / no capability env) are unchanged.
		if cfg.IsDedicatedTerminal && len(mcpEnv) > 0 {
			keys := make([]string, 0, len(mcpEnv))
			for key := range mcpEnv {
				keys = append(keys, key)
			}
			ptyArgs = append(ptyArgs, agent.CodexMCPArgs(agent.ResolveCuanMCPBinary(), []string{"mcp"}, keys)...)
			if mcpEnv["CUAN_PROJECT_TERMINAL_GIT"] == "1" && mcpEnv["CUAN_AUTH_TOKEN"] != "" {
				ptyArgs = append(ptyArgs, projectTerminalCodexApprovalArgs(workDir)...)
			}
		}
	case "opencode":
		// OpenCode v2 runs one message with `opencode run <message>` from the
		// workspace, and rejects --add-dir/--model. A chat turn is a message, not
		// a new interactive TUI, so it must use the run subcommand. --standalone
		// keeps the turn on a private server: parallel turns against one brain
		// HOME otherwise race the shared background service's port.
		// Resolve through the shared harness search, not PATH alone: the official
		// installer puts the CLI in ~/.opencode/bin, which a service's PATH usually
		// lacks. PATH-only lookup made a brain that Settings reported as installed
		// fail with "Could not start the CLI".
		executable = agent.ResolveHarnessExecutable("opencode")
		if executable == "" {
			err = fmt.Errorf("task harness opencode is not installed")
		}
		if cfg.Prompt != "" {
			ptyArgs = []string{"run", "--standalone", cfg.Prompt}
		} else {
			ptyArgs = []string{"--standalone"}
		}
	case "commandcode":
		executable, err = exec.LookPath("commandcode")
		if err != nil || executable == "" {
			for _, candidate := range []string{
				"/home/dev/.local/bin/commandcode",
				"/home/ubuntu/.local/bin/commandcode",
				"/usr/local/bin/commandcode",
			} {
				if _, e := os.Stat(candidate); e == nil {
					executable = candidate
					err = nil
					break
				}
			}
		}
		ptyArgs = []string{"--yolo", "--add-dir", workDir}
		if cfg.Prompt != "" {
			ptyArgs = append(ptyArgs, cfg.Prompt)
		}
		if cfg.Model != "" && cfg.Model != "commandcode-default" && cfg.Model != "default" {
			ptyArgs = append(ptyArgs, "-m", cfg.Model)
		}
	case "shell":
		executable = FindShell(m.cfg.DefaultShell)
		ptyArgs = []string{"-i"}
	default:
		return nil, fmt.Errorf("unsupported task harness %q", commandLabel)
	}
	if commandLabel == "agy" && cfg.Model != "" {
		if !regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,119}$`).MatchString(cfg.Model) {
			return nil, fmt.Errorf("invalid model identifier")
		}
		ptyArgs = append(ptyArgs, "--model", cfg.Model)
	}
	for _, file := range cfg.AttachmentPaths {
		if commandLabel == "agy" || commandLabel == "claude" {
			ptyArgs = append(ptyArgs, "--add-dir", filepath.Dir(file))
		}
		if commandLabel == "codex" {
			ext := strings.ToLower(filepath.Ext(file))
			if ext == ".png" || ext == ".jpg" || ext == ".jpeg" || ext == ".gif" {
				ptyArgs = append(ptyArgs, "--image", file)
			}
		}
	}
	if commandLabel == "codex" && cfg.Prompt != "" {
		ptyArgs = append(ptyArgs, "--", cfg.Prompt)
	}
	if err != nil || executable == "" {
		return nil, fmt.Errorf("task harness %s is not installed", commandLabel)
	}

	m.mu.Lock()
	// A watch shell can be replaced, but never launch a duplicate active agent.
	if runs := m.histories[taskID]; len(runs) > 0 && runs[len(runs)-1].Status == "running" {
		m.mu.Unlock()
		return nil, fmt.Errorf("agent already running for this task")
	}
	// Replace any idle terminal session with the requested agent.
	if existing, exists := m.sessions[taskID]; exists && !existing.IsClosed() {
		_ = existing.Close()
		delete(m.sessions, taskID)
	}
	// Keep launch reservation until process and history are installed.

	lockPath, lockErr := m.taskLockPath(taskID)
	if lockErr != nil {
		m.mu.Unlock()
		return nil, lockErr
	}
	active, lockErr := taskprocess.Active(lockPath)
	if lockErr != nil || active {
		m.mu.Unlock()
		if active {
			return nil, taskprocess.ErrActive
		}
		return nil, fmt.Errorf("task execution ownership unavailable: %w", lockErr)
	}

	category := task.NormalizeExecutionCategory(cfg.ExecutionCategory)
	if category == "" {
		category = task.ExecutionCategoryCode
	}

	isDedicatedTerminal := cfg.IsDedicatedTerminal || strings.HasPrefix(taskID, "project-term-")

	var projLease io.Closer
	if cfg.ProjectID != "" && !isDedicatedTerminal {
		// Schema migration barrier: check if migration lock is active
		if migPath, mErr := m.projectMigrationLockPath(cfg.ProjectID); mErr == nil {
			if mActive, _ := taskprocess.Active(migPath); mActive {
				m.mu.Unlock()
				return nil, taskprocess.ErrActive
			}
		}

		if category == task.ExecutionCategoryOps {
			// Ops lane: check ops lock only (non-blocking vs code lock!)
			pPath, pErr := m.projectOpsLockPath(cfg.ProjectID)
			if pErr != nil {
				m.mu.Unlock()
				return nil, pErr
			}
			pActive, pErr := taskprocess.Active(pPath)
			if pErr != nil || pActive {
				m.mu.Unlock()
				if pActive {
					return nil, taskprocess.ErrActive
				}
				return nil, fmt.Errorf("project ops execution ownership unavailable: %w", pErr)
			}
			projLease, pErr = taskprocess.Acquire(pPath)
			if pErr != nil {
				m.mu.Unlock()
				return nil, pErr
			}
		} else if category == task.ExecutionCategoryReadOnly {
			// Readonly: shared reader pool! Only blocked by active migration lock (checked above)
		} else {
			// Code lane: git deployment lock
			if activeTaskID, exists := m.projectSessions[cfg.ProjectID]; exists && activeTaskID != taskID && !strings.HasPrefix(activeTaskID, "project-term-") {
				if sess, ok := m.sessions[activeTaskID]; ok && !sess.IsClosed() {
					m.mu.Unlock()
					return nil, taskprocess.ErrActive
				}
			}
			pPath, pErr := m.projectLockPath(cfg.ProjectID)
			if pErr != nil {
				m.mu.Unlock()
				return nil, pErr
			}
			pActive, pErr := taskprocess.Active(pPath)
			if pErr != nil || pActive {
				m.mu.Unlock()
				if pActive {
					return nil, taskprocess.ErrActive
				}
				return nil, fmt.Errorf("project execution ownership unavailable: %w", pErr)
			}
			projLease, pErr = taskprocess.Acquire(pPath)
			if pErr != nil {
				m.mu.Unlock()
				return nil, pErr
			}
		}
	}

	supervisor, supervisorErr := os.Executable()
	if supervisorErr != nil {
		if projLease != nil {
			_ = projLease.Close()
		}
		m.mu.Unlock()
		return nil, supervisorErr
	}
	supervisedArgs := append([]string{taskprocess.Command, lockPath, strconv.Itoa(os.Getpid()), "--", executable}, ptyArgs...)
	sessionID := generateSessionID()

	closeCodex := func() {}
	if commandLabel == "codex" && cfg.CodexProfile != "" {
		codexHome, release, err := agent.OpenCodexRunHome(cfg.CodexProfile)
		if err != nil {
			if projLease != nil {
				_ = projLease.Close()
			}
			m.mu.Unlock()
			return nil, fmt.Errorf("open task Codex profile: %w", err)
		}
		closeCodex = release
		for _, key := range []string{"HOME", "CODEX_HOME", "OPENAI_API_KEY", "CODEX_API_KEY", "CUSTOM_API_KEY"} {
			delete(cfg.DelegatedEnv, key)
		}
		cfg.Env = append(cfg.Env, "HOME="+cfg.CodexProfile, "CODEX_HOME="+codexHome, "OPENAI_API_KEY=", "CODEX_API_KEY=", "CUSTOM_API_KEY=")
	}
	delegatedEnv := make(map[string]string, len(cfg.DelegatedEnv))
	for k, v := range cfg.DelegatedEnv {
		delegatedEnv[k] = v
	}
	if cfg.IsDedicatedTerminal {
		if token := mcpEnv["CUAN_AUTH_TOKEN"]; token != "" {
			delegatedEnv["CUAN_AUTH_TOKEN"] = token
		}
	}
	ptyCfg := PTYConfig{
		TaskID:       taskID,
		WorkDir:      workDir,
		Shell:        supervisor,
		Args:         supervisedArgs,
		Env:          ensureResourceGuardrailEnv(cfg.Env),
		DelegatedEnv: delegatedEnv,
		InitialCols:  cols,
		InitialRows:  rows,
	}

	// A task outlives the HTTP request that starts it, with a bounded lifetime.
	runContext, cancel := context.WithTimeout(context.Background(), 8*time.Hour)
	proc, err := SpawnPTY(runContext, ptyCfg)
	if err != nil {
		closeCodex()
		if projLease != nil {
			_ = projLease.Close()
		}
		cancel()
		m.mu.Unlock()
		return nil, fmt.Errorf("spawn agent pty for task %s: %w", taskID, err)
	}

	sess := NewSession(sessionID, taskID, proc, mode, cfg.OnOutput)
	// Record the launch capability honestly from the spawned argv, exactly
	// like the project-terminal paths. A dedicated explicitly launched Codex
	// terminal carries the approval block when its env armed the capability,
	// so attach accepts it directly; anything else records false and attach
	// replaces it instead of mistaking the default for a capable session.
	sess.SetLaunchGitEnabled(commandLabel == "codex" && projectTerminalGitLaunchApproved(ptyArgs))

	history := &TaskRunHistory{
		ID:        generateSessionID(),
		AttemptID: cfg.AttemptID,
		TaskID:    taskID,
		SessionID: sessionID,
		AgentID:   agentID,
		AgentName: agentName,
		Command:   commandLabel,
		Status:    "running",
		StartedAt: time.Now().UTC(),
	}

	m.sessions[taskID] = sess
	runs := append(m.histories[taskID], history)
	if len(runs) > 20 {
		runs = runs[len(runs)-20:]
	}
	m.histories[taskID] = runs
	if cfg.ProjectID != "" && !isDedicatedTerminal {
		m.projectSessions[cfg.ProjectID] = taskID
	}
	// A dedicated "Terminal ·" task is addressed two ways: explicit-launch
	// bookkeeping by task ID (this session), project-terminal attach/status
	// by the canonical session key. Record the alias at launch — not only
	// when a browser first attaches — so every lookup direction resolves
	// the same PTY and attach never spawns a competing duplicate.
	if isDedicatedTerminal && cfg.ProjectID != "" {
		if m.taskAliases == nil {
			m.taskAliases = make(map[string]string)
		}
		m.taskAliases[taskID] = ProjectSessionKey(cfg.ProjectID, taskID)
	}
	m.mu.Unlock()
	if isDedicatedTerminal && cfg.ProjectID != "" {
		m.persistTaskAliases()
	}

	// Monitor completion in background to record exit code and duration
	go func() {
		defer closeCodex()
		defer func() {
			if projLease != nil {
				_ = projLease.Close()
			}
		}()
		defer cancel()
		_ = proc.Wait()
		select {
		case <-sess.readerDone:
		case <-time.After(3 * time.Second):
		}
		exitCode := proc.ExitCode()
		m.mu.Lock()
		if cfg.ProjectID != "" && !isDedicatedTerminal && m.projectSessions[cfg.ProjectID] == taskID {
			delete(m.projectSessions, cfg.ProjectID)
		}
		history.FinishedAt = time.Now().UTC()
		history.DurationMs = history.FinishedAt.Sub(history.StartedAt).Milliseconds()
		history.ExitCode = exitCode
		if (exitCode == 0 && history.EndReason != "provider_quota" && history.EndReason != "provider_restricted") || history.EndReason == "agent_report" {
			history.Status = "completed"
		} else {
			history.Status = "failed"
		}

		snapshot := *history
		m.mu.Unlock()
		if cfg.OnExit != nil {
			cfg.OnExit(&snapshot)
		}
	}()

	return sess, nil
}

// FinishReportedSession closes only the exact active attempt that submitted a
// validated final report. The actual signal exit code remains in history.
func (m *Manager) FinishReportedSession(taskID, attemptID string, acceptedAt time.Time) bool {
	m.mu.Lock()
	runs := m.histories[taskID]
	sess := m.sessions[taskID]
	if len(runs) == 0 || sess == nil {
		m.mu.Unlock()
		return false
	}
	h := runs[len(runs)-1]
	if h.AttemptID != attemptID || h.SessionID != sess.ID() || h.Status != "running" || sess.IsClosed() || sess.LastInputAt().After(acceptedAt) {
		m.mu.Unlock()
		return false
	}
	h.EndReason = "agent_report"
	delete(m.sessions, taskID)
	m.mu.Unlock()
	_ = sess.Close()
	return true
}

// StopQuotaAttempt closes only the attempt whose output reported a usage limit.
func (m *Manager) StopQuotaAttempt(taskID, attemptID string) bool {
	return m.stopProviderAttempt(taskID, attemptID, "provider_quota")
}
func (m *Manager) StopRestrictedAttempt(taskID, attemptID string) bool {
	return m.stopProviderAttempt(taskID, attemptID, "provider_restricted")
}
func (m *Manager) stopProviderAttempt(taskID, attemptID, reason string) bool {
	m.mu.Lock()
	runs := m.histories[taskID]
	sess := m.sessions[taskID]
	if len(runs) == 0 || sess == nil {
		m.mu.Unlock()
		return false
	}
	h := runs[len(runs)-1]
	if h.AttemptID != attemptID || h.SessionID != sess.ID() || h.Status != "running" {
		m.mu.Unlock()
		return false
	}
	h.EndReason = reason
	if sess.IsPersistent() {
		m.mu.Unlock()
		return true
	}
	delete(m.sessions, taskID)
	m.mu.Unlock()
	_ = sess.Close()
	return true
}

// GetTaskHistory returns all execution history records for a task.
func (m *Manager) GetTaskHistory(taskID string) []*TaskRunHistory {
	m.mu.RLock()
	defer m.mu.RUnlock()

	list, exists := m.histories[taskID]
	if !exists {
		return []*TaskRunHistory{}
	}
	result := make([]*TaskRunHistory, len(list))
	for i, h := range list {
		clone := *h
		result[i] = &clone
	}
	return result
}

func (m *Manager) taskLockPath(taskID string) (string, error) {
	if !validTaskIDRegex.MatchString(taskID) {
		return "", ErrInvalidTaskID
	}
	root, err := filepath.Abs(filepath.Join(m.cfg.WorkspacesDir, ".task-execution-locks"))
	if err != nil {
		return "", err
	}
	if err = os.MkdirAll(root, 0700); err != nil {
		return "", err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	return filepath.Join(root, taskID+".lock"), nil
}
func (m *Manager) TaskExecutionActive(taskID string) (bool, error) {
	path, err := m.taskLockPath(taskID)
	if err != nil {
		return false, err
	}
	return taskprocess.Active(path)
}

func (m *Manager) projectLockPath(projectID string) (string, error) {
	if !validTaskIDRegex.MatchString(projectID) {
		return "", fmt.Errorf("invalid project ID: %s", projectID)
	}
	root, err := filepath.Abs(filepath.Join(m.cfg.WorkspacesDir, ".task-execution-locks"))
	if err != nil {
		return "", err
	}
	if err = os.MkdirAll(root, 0700); err != nil {
		return "", err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "project_"+projectID+".lock"), nil
}

func (m *Manager) projectOpsLockPath(projectID string) (string, error) {
	if !validTaskIDRegex.MatchString(projectID) {
		return "", fmt.Errorf("invalid project ID: %s", projectID)
	}
	root, err := filepath.Abs(filepath.Join(m.cfg.WorkspacesDir, ".task-execution-locks"))
	if err != nil {
		return "", err
	}
	if err = os.MkdirAll(root, 0700); err != nil {
		return "", err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "project_"+projectID+"_ops.lock"), nil
}

func (m *Manager) projectMigrationLockPath(projectID string) (string, error) {
	if !validTaskIDRegex.MatchString(projectID) {
		return "", fmt.Errorf("invalid project ID: %s", projectID)
	}
	root, err := filepath.Abs(filepath.Join(m.cfg.WorkspacesDir, ".task-execution-locks"))
	if err != nil {
		return "", err
	}
	if err = os.MkdirAll(root, 0700); err != nil {
		return "", err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "project_"+projectID+"_migration.lock"), nil
}

func (m *Manager) ProjectLaneActive(projectID string, lane string) (bool, error) {
	if projectID == "" {
		return false, nil
	}
	normalizedLane := task.NormalizeExecutionCategory(lane)
	if normalizedLane == "" {
		normalizedLane = task.ExecutionCategoryCode
	}

	// Active schema migration blocks ALL lanes
	migPath, err := m.projectMigrationLockPath(projectID)
	if err == nil {
		if active, aErr := taskprocess.Active(migPath); aErr == nil && active {
			return true, nil
		}
	}

	if normalizedLane == task.ExecutionCategoryReadOnly {
		// Readonly lane only blocked by active schema migration
		return false, nil
	}

	if normalizedLane == task.ExecutionCategoryOps {
		// Ops lane: check ops lock
		opsPath, err := m.projectOpsLockPath(projectID)
		if err != nil {
			return false, err
		}
		return taskprocess.Active(opsPath)
	}

	// Code lane: check git deployment lock
	m.mu.RLock()
	if activeTaskID, exists := m.projectSessions[projectID]; exists && activeTaskID != "" && !strings.HasPrefix(activeTaskID, "project-term-") {
		if sess, ok := m.sessions[activeTaskID]; ok && !sess.IsClosed() {
			m.mu.RUnlock()
			return true, nil
		}
	}
	m.mu.RUnlock()
	path, err := m.projectLockPath(projectID)
	if err != nil {
		return false, err
	}
	return taskprocess.Active(path)
}

func (m *Manager) ProjectExecutionActive(projectID string) (bool, error) {
	return m.ProjectLaneActive(projectID, task.ExecutionCategoryCode)
}

func (m *Manager) AcquireProjectExecutionLease(projectID string) (io.Closer, error) {
	if projectID == "" {
		return nil, fmt.Errorf("project ID cannot be empty")
	}
	path, err := m.projectLockPath(projectID)
	if err != nil {
		return nil, err
	}
	return taskprocess.Acquire(path)
}

// AcquireTaskExecutionLease prevents a provider process starting during cleanup.
// The caller must close the lease; active or uncertain ownership refuses cleanup.
func (m *Manager) AcquireTaskExecutionLease(taskID string) (io.Closer, error) {
	path, err := m.taskLockPath(taskID)
	if err != nil {
		return nil, err
	}
	return taskprocess.Acquire(path)
}

type ProjectActiveRunner struct {
	ProjectID    string    `json:"project_id"`
	TaskID       string    `json:"task_id"`
	PID          int       `json:"pid,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	LastActivity time.Time `json:"last_activity"`
	RecentOutput string    `json:"recent_output,omitempty"`
}

func (m *Manager) GetProjectActiveRunner(projectID string) *ProjectActiveRunner {
	if projectID == "" {
		return nil
	}
	m.mu.Lock()
	activeTaskID, exists := m.projectSessions[projectID]
	if !exists || activeTaskID == "" || strings.HasPrefix(activeTaskID, "project-term-") {
		m.mu.Unlock()
		return nil
	}
	sess, ok := m.sessions[activeTaskID]
	if !ok || sess.IsClosed() {
		delete(m.projectSessions, projectID)
		m.mu.Unlock()
		return nil
	}
	var pid int
	if sess.PTY() != nil {
		pid = sess.PTY().PID()
		if pid <= 0 || (syscall.Kill(pid, 0) != nil && errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)) {
			delete(m.projectSessions, projectID)
			delete(m.sessions, activeTaskID)
			_ = sess.Close()
			m.mu.Unlock()
			return nil
		}
	}
	var output string
	if buf := sess.historyBuffer; buf != nil {
		b := buf.Bytes()
		if len(b) > 2000 {
			output = string(b[len(b)-2000:])
		} else {
			output = string(b)
		}
	}
	createdAt := sess.CreatedAt()
	lastActivity := sess.LastActivity()
	m.mu.Unlock()

	return &ProjectActiveRunner{
		ProjectID:    projectID,
		TaskID:       activeTaskID,
		PID:          pid,
		CreatedAt:    createdAt,
		LastActivity: lastActivity,
		RecentOutput: output,
	}
}

// ActiveProjectRunners returns a snapshot of all active project runners with live processes.
func (m *Manager) ActiveProjectRunners() []*ProjectActiveRunner {
	m.mu.RLock()
	var projects []string
	for pID := range m.projectSessions {
		projects = append(projects, pID)
	}
	m.mu.RUnlock()

	var result []*ProjectActiveRunner
	for _, pID := range projects {
		if active := m.GetProjectActiveRunner(pID); active != nil {
			result = append(result, active)
		}
	}
	return result
}

// ensureResourceGuardrailEnv injects sensible resource constraints into task runner environments
// so background test suites or compiler runs (go test, node) do not overwhelm memory or CPU on small instances.
func ensureResourceGuardrailEnv(env []string) []string {
	hasGoMaxProcs := false
	hasNodeOptions := false
	hasGoMemLimit := false
	hasGoGC := false
	for _, e := range env {
		if strings.HasPrefix(e, "GOMAXPROCS=") {
			hasGoMaxProcs = true
		}
		if strings.HasPrefix(e, "NODE_OPTIONS=") {
			hasNodeOptions = true
		}
		if strings.HasPrefix(e, "GOMEMLIMIT=") {
			hasGoMemLimit = true
		}
		if strings.HasPrefix(e, "GOGC=") {
			hasGoGC = true
		}
	}
	res := append([]string(nil), env...)
	if !hasGoMaxProcs {
		res = append(res, "GOMAXPROCS=1")
	}
	if !hasNodeOptions {
		res = append(res, "NODE_OPTIONS=--max-old-space-size=512")
	}
	if !hasGoMemLimit {
		res = append(res, "GOMEMLIMIT=400MiB")
	}
	if !hasGoGC {
		res = append(res, "GOGC=50")
	}
	return res
}
