package terminal

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/task"
	"github.com/buchin/cuan/internal/taskprocess"
)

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
		if !terminalModelIDRegex.MatchString(cfg.Model) {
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
