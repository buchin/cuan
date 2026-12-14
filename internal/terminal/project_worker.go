package terminal

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/buchin/cuan/internal/agent"
)

// ProjectWorkerPayload contains all parameters needed to initialize a detached project terminal session.
type ProjectWorkerPayload struct {
	ProjectID string `json:"project_id"`
	// OwnerTaskID scopes this worker to one dedicated "Terminal ·" task. Empty
	// keeps the legacy project-wide shell.
	RecoveryRepository string   `json:"recovery_repository,omitempty"`
	OwnerTaskID        string   `json:"owner_task_id,omitempty"`
	WorkDir            string   `json:"work_dir"`
	Shell              string   `json:"shell,omitempty"`
	Cols               uint16   `json:"cols,omitempty"`
	Rows               uint16   `json:"rows,omitempty"`
	Env                []string `json:"env,omitempty"`
	OwnerID            string   `json:"owner_id,omitempty"`
	AccountID          string   `json:"account_id,omitempty"`
	AccountLabel       string   `json:"account_label,omitempty"`
	ModelID            string   `json:"model_id,omitempty"`
	Provider           string   `json:"provider,omitempty"`
	// Prompt, when set, is the brain-handoff summary the replacement
	// session opens with (same workdir/branch as the outgoing session).
	// Delivered as argv per harness, mirroring RunTaskAgent.
	Prompt string `json:"prompt,omitempty"`
}

// ProjectWorkerMeta describes the active brain and session metadata for a detached project worker.
type ProjectWorkerMeta struct {
	ProjectID    string `json:"project_id"`
	SessionID    string `json:"session_id,omitempty"`
	WorkDir      string `json:"work_dir,omitempty"`
	AccountID    string `json:"account_id,omitempty"`
	AccountLabel string `json:"account_label,omitempty"`
	ModelID      string `json:"model_id,omitempty"`
	Provider     string `json:"provider,omitempty"`
	// GitEnabled records whether the worker was launched with the
	// Owner-authorized Git tools approved. Workers spawned before that
	// capability existed carry no field and read as false, so the server
	// replaces them on the next attach instead of reattaching a Codex
	// session that can never publish.
	// The old git_enabled bit only proved push approval. Treat it as stale.
	GitEnabled      bool `json:"git_tools_guided_v7,omitempty"`
	RecoverySandbox bool `json:"recovery_runtime_v2,omitempty"`
}

// buildProjectWorkerMeta derives the on-disk worker record from the launch
// payload. gitApproved must come from the resolved launch argv (see
// projectTerminalGitLaunchApproved), never re-derived from env.
func buildProjectWorkerMeta(payload ProjectWorkerPayload, sessionID string, gitApproved bool) ProjectWorkerMeta {
	return ProjectWorkerMeta{
		ProjectID:       strings.TrimSpace(payload.ProjectID),
		SessionID:       sessionID,
		WorkDir:         payload.WorkDir,
		AccountID:       payload.AccountID,
		AccountLabel:    payload.AccountLabel,
		ModelID:         payload.ModelID,
		Provider:        payload.Provider,
		GitEnabled:      gitApproved,
		RecoverySandbox: payload.RecoveryRepository != "",
	}
}

// envHarnessLabel reads the resolved harness the same way
// ResolveProjectTerminalExecutable does (CUAN_AGENT_HARNESS env wins, then
// the payload's provider label).
func envHarnessLabel(env []string, provider string) string {
	for _, e := range env {
		if strings.HasPrefix(e, "CUAN_AGENT_HARNESS=") {
			if label := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(e, "CUAN_AGENT_HARNESS="))); label != "" {
				return label
			}
		}
	}
	return strings.ToLower(strings.TrimSpace(provider))
}

// appendProjectWorkerPromptArgs delivers the handoff prompt as argv using
// each harness's own initial-prompt surface — the same shapes RunTaskAgent
// uses for cfg.Prompt. Harnesses without a safe argv prompt surface in
// interactive mode (opencode's positional is the workspace dir, grok,
// plain shell) get no injection rather than a launch-breaking guess.
func appendProjectWorkerPromptArgs(args []string, harness, prompt string) []string {
	switch harness {
	case "codex", "openai":
		return append(args, "--", prompt)
	case "agy", "antigravity", "gemini":
		return append(args, "--prompt-interactive", prompt)
	case "claude", "anthropic", "commandcode":
		return append(args, prompt)
	}
	return args
}

var projectQuotaANSI = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]`)

type projectQuotaWatcher struct {
	mu       sync.Mutex
	ownerID  string
	acctID   string
	modelID  string
	tail     string
	recorded bool
}

func newProjectQuotaWatcher(ownerID, acctID, modelID string) *projectQuotaWatcher {
	if ownerID == "" || acctID == "" {
		return nil
	}
	return &projectQuotaWatcher{
		ownerID: ownerID,
		acctID:  acctID,
		modelID: modelID,
	}
}

func (w *projectQuotaWatcher) Observe(chunk []byte) {
	if w == nil || len(chunk) == 0 {
		return
	}
	w.mu.Lock()
	if w.recorded {
		w.mu.Unlock()
		return
	}
	w.tail += string(chunk)
	if len(w.tail) > 8192 {
		w.tail = w.tail[len(w.tail)-8192:]
	}
	plain := strings.Join(strings.Fields(projectQuotaANSI.ReplaceAllString(w.tail, "")), " ")
	hit := (strings.Contains(plain, "Individual quota reached") && strings.Contains(plain, "Please upgrade your subscription")) ||
		(strings.Contains(plain, "RESOURCE_EXHAUSTED") && strings.Contains(plain, "Individual quota reached"))
	if !hit {
		w.mu.Unlock()
		return
	}
	w.recorded = true
	w.mu.Unlock()

	duration, resetStr, _ := agent.ParseProviderQuotaResetDuration(plain)
	if duration > 24*time.Hour {
		duration = 24 * time.Hour
	}
	if w.modelID != "" {
		_ = agent.RecordProviderModelQuotaWithDuration(w.ownerID, w.acctID, w.modelID, duration)
	} else {
		_ = agent.RecordProviderAccountQuotaWithDuration(w.ownerID, w.acctID, duration, resetStr)
	}
}

func projectWorkerMetaPath(projectID string) string {
	safeID := safeSocketNameRegex.ReplaceAllString(strings.TrimPrefix(strings.TrimSpace(projectID), "project-term-"), "_")
	return filepath.Join(socketDir(), "cuan-workers", fmt.Sprintf("project-meta-%s.json", safeID))
}

// ReadProjectWorkerMeta reads the active brain metadata for a detached project terminal worker, if present.
func ReadProjectWorkerMeta(projectID string) (*ProjectWorkerMeta, bool) {
	if strings.TrimSpace(projectID) == "" {
		return nil, false
	}
	data, err := os.ReadFile(projectWorkerMetaPath(projectID))
	if err != nil {
		return nil, false
	}
	var meta ProjectWorkerMeta
	if err := json.Unmarshal(data, &meta); err != nil {
		return nil, false
	}
	return &meta, true
}

// ReadProjectWorkerWorkDir returns the active working directory of a detached project terminal worker, if known.
func ReadProjectWorkerWorkDir(projectID string) string {
	trimmed := strings.TrimSpace(projectID)
	if trimmed == "" {
		return ""
	}
	if meta, ok := ReadProjectWorkerMeta(trimmed); ok && strings.TrimSpace(meta.WorkDir) != "" {
		return strings.TrimSpace(meta.WorkDir)
	}
	safeID := safeSocketNameRegex.ReplaceAllString(strings.TrimPrefix(trimmed, "project-term-"), "_")
	payloadFile := filepath.Join(socketDir(), "cuan-workers", fmt.Sprintf("project-payload-%s.json", safeID))
	if data, err := os.ReadFile(payloadFile); err == nil {
		var payload ProjectWorkerPayload
		if json.Unmarshal(data, &payload) == nil && strings.TrimSpace(payload.WorkDir) != "" {
			return strings.TrimSpace(payload.WorkDir)
		}
	}
	return ""
}

// ProjectSocketPath returns the standard Unix domain socket path for a project
// terminal session. ownerTaskID scopes it to one dedicated "Terminal ·" task.
func ProjectSocketPath(projectID string, ownerTaskID ...string) string {
	return SocketPath(ProjectSessionKey(projectID, ownerTaskID...))
}

// ProjectSocketExists checks whether an active Unix domain socket bridge exists
// for the project terminal (optionally scoped to one owner task).
func ProjectSocketExists(projectID string, ownerTaskID ...string) bool {
	return SocketExists(ProjectSessionKey(projectID, ownerTaskID...))
}

// RunProjectWorker executes the project shell inside a persistent PTY and serves it via SocketBridge.
func RunProjectWorker(ctx context.Context, payload ProjectWorkerPayload) error {
	projectID := strings.TrimSpace(payload.ProjectID)
	if projectID == "" {
		return errors.New("project id is required")
	}

	sessionKey := ProjectSessionKey(projectID, payload.OwnerTaskID)
	sockPath := ProjectSocketPath(projectID, payload.OwnerTaskID)

	// Clean up lingering socket file from previous run if any
	_ = os.Remove(sockPath)

	execPath, args, env := ResolveProjectTerminalExecutable(payload.WorkDir, payload.Shell, payload.Env)
	if execPath == "" {
		return errors.New("the selected project terminal harness is unavailable")
	}

	env, closeCodex, err := leaseProjectCodexProfile(env)
	if err != nil {
		return fmt.Errorf("open project Codex profile: %w", err)
	}
	defer closeCodex()

	gitApproved := projectTerminalGitLaunchApproved(args)
	if payload.RecoveryRepository == "" && strings.TrimSpace(payload.Prompt) != "" {
		args = appendProjectWorkerPromptArgs(args, envHarnessLabel(env, payload.Provider), strings.TrimSpace(payload.Prompt))
	}
	if payload.RecoveryRepository != "" {
		var cleanup func()
		execPath, args, env, cleanup, err = prepareRecoverySandbox(ctx, payload, execPath, args, env)
		if err != nil {
			return fmt.Errorf("prepare recovery sandbox: %w", err)
		}
		defer cleanup()
	}

	cols := payload.Cols
	if cols == 0 {
		cols = 80
	}
	rows := payload.Rows
	if rows == 0 {
		rows = 24
	}

	delegated := codexProjectTerminalEnv(env)
	if payload.RecoveryRepository == "" {
		if mcpEnv := extractCuanMCPEnv(env); mcpEnv["CUAN_AUTH_TOKEN"] != "" {
			if delegated == nil {
				delegated = make(map[string]string)
			}
			delegated["CUAN_AUTH_TOKEN"] = mcpEnv["CUAN_AUTH_TOKEN"]
		}
	}
	ptyCfg := PTYConfig{
		TaskID:       sessionKey,
		WorkDir:      payload.WorkDir,
		Shell:        execPath,
		Args:         args,
		InitialCols:  cols,
		InitialRows:  rows,
		Env:          ensureResourceGuardrailEnv(env),
		DelegatedEnv: delegated,
	}

	spawnCtx := context.Background()
	if ctx != nil {
		spawnCtx = context.WithoutCancel(ctx)
	}

	proc, err := SpawnPTY(spawnCtx, ptyCfg)
	if err != nil {
		return fmt.Errorf("spawn pty for project %s: %w", projectID, err)
	}
	defer proc.Close()

	sessionID := fmt.Sprintf("proj-sess-%s-%d", projectID, time.Now().Unix())
	quotaWatcher := newProjectQuotaWatcher(payload.OwnerID, payload.AccountID, payload.ModelID)
	var onOutput func([]byte)
	if quotaWatcher != nil {
		onOutput = quotaWatcher.Observe
	}
	sess := NewSession(sessionID, sessionKey, proc, ModeInteractive, onOutput)
	sess.SetPersistent(true)
	sess.SetLaunchGitEnabled(gitApproved)
	defer sess.Close()

	bridge, err := NewSocketBridge(sess, sockPath)
	if err != nil {
		return fmt.Errorf("create socket bridge at %s: %w", sockPath, err)
	}
	defer bridge.Close()

	guardrailCtx, cancelGuardrail := context.WithCancel(spawnCtx)
	defer cancelGuardrail()
	if proc.cmd != nil && proc.cmd.Process != nil && proc.cmd.Process.Pid > 0 {
		go RunTerminalMemoryGuardrail(guardrailCtx, proc.cmd.Process.Pid, proc.ptyFile, GetTerminalMaxRSSMB(), 5*time.Second)
	}

	// Nothing else owns a detached worker once its client goes away. Release it,
	// and with it the agent, instead of running for days against the host that
	// serves production.
	idleReleased := make(chan time.Duration, 1)
	go runProjectWorkerIdleReaper(guardrailCtx, sess, bridge, ProjectTerminalIdleTimeout(), 0, func(idle time.Duration) {
		select {
		case idleReleased <- idle:
		default:
		}
	})

	// Write worker metadata/PID
	statusDir := filepath.Join(socketDir(), "cuan-workers")
	_ = os.MkdirAll(statusDir, 0755)
	// Name the pid file after the session key this worker serves, so a task-scoped
	// worker and the project-wide one never overwrite each other's record.
	safeID := safeSocketNameRegex.ReplaceAllString(sessionKey, "_")
	pidFile := filepath.Join(statusDir, fmt.Sprintf("project_%s.pid", safeID))
	_ = os.WriteFile(pidFile, []byte(strconv.Itoa(os.Getpid())), 0644)
	defer os.Remove(pidFile)
	if unit := strings.TrimSpace(os.Getenv("CUAN_WORKER_SCOPE_UNIT")); unit != "" {
		scopeFile := pidFile + ".scope"
		_ = os.WriteFile(scopeFile, []byte(unit), 0644)
		defer os.Remove(scopeFile)
	}

	// Record the meta under both the project id (legacy readers) and the
	// session key (scoped readers, matching terminateScopedProjectWorker).
	// Without the session-key record a task-scoped worker overwrote the
	// project-wide brain info while its own capability stayed invisible.
	metaFiles := []string{projectWorkerMetaPath(sessionKey)}
	if payload.RecoveryRepository == "" && projectWorkerMetaPath(projectID) != metaFiles[0] {
		metaFiles = append(metaFiles, projectWorkerMetaPath(projectID))
	}
	if metaBytes, mErr := json.Marshal(buildProjectWorkerMeta(payload, sessionID, gitApproved)); mErr == nil {
		for _, metaFile := range metaFiles {
			_ = os.WriteFile(metaFile, metaBytes, 0600)
		}
	}
	defer func() {
		for _, metaFile := range metaFiles {
			_ = os.Remove(metaFile)
		}
	}()

	// Detached project workers survive parent restarts and must ignore stray SIGHUP.
	signal.Ignore(syscall.SIGHUP)
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGTERM, syscall.SIGINT)
	defer signal.Stop(sigChan)

	select {
	case <-proc.waitDone:
		log.Printf("[ProjectWorker] Shell process exited for project %s", projectID)
	case sig := <-sigChan:
		log.Printf("[ProjectWorker] Received signal %v, terminating project %s", sig, projectID)
	case <-ctx.Done():
		log.Printf("[ProjectWorker] Context cancelled for project %s", projectID)
	case idle := <-idleReleased:
		releaseIdleProjectWorker(projectID, idle)
	}

	_ = os.Remove(sockPath)
	return nil
}

// RunProjectWorkerCLI parses command line arguments and runs the project worker session.
func RunProjectWorkerCLI(args []string) int {
	flags := flag.NewFlagSet("worker-project", flag.ExitOnError)
	payloadFile := flags.String("payload-file", "", "Path to JSON file containing ProjectWorkerPayload")
	projectID := flags.String("project-id", "", "Project ID")
	workDir := flags.String("work-dir", "", "Working directory")
	shell := flags.String("shell", "", "Shell path")
	cols := flags.Uint("cols", 80, "Initial columns")
	rows := flags.Uint("rows", 24, "Initial rows")
	_ = flags.Parse(args)

	var payload ProjectWorkerPayload
	if *payloadFile != "" {
		data, err := os.ReadFile(*payloadFile)
		if err != nil {
			log.Printf("[ProjectWorker] Failed to read payload file %s: %v", *payloadFile, err)
			return 1
		}
		if err := json.Unmarshal(data, &payload); err != nil {
			log.Printf("[ProjectWorker] Failed to unmarshal payload JSON: %v", err)
			return 1
		}
	} else {
		payload = ProjectWorkerPayload{
			ProjectID: *projectID,
			WorkDir:   *workDir,
			Shell:     *shell,
			Cols:      uint16(*cols),
			Rows:      uint16(*rows),
		}
	}

	if payload.ProjectID == "" {
		log.Println("[ProjectWorker] Error: project-id is required")
		return 1
	}

	if err := RunProjectWorker(context.Background(), payload); err != nil {
		log.Printf("[ProjectWorker] Run failed: %v", err)
		return 1
	}
	return 0
}

// waitForProjectSocket polls for the worker's socket until it appears, the
// worker exits, or the timeout elapses. A nil exited channel waits the full
// timeout.
func waitForProjectSocket(payload ProjectWorkerPayload, timeout time.Duration, exited <-chan struct{}) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if ProjectSocketExists(payload.ProjectID, payload.OwnerTaskID) {
			if payload.RecoveryRepository == "" {
				return true
			}
			if meta, ok := ReadProjectWorkerMeta(ProjectSessionKey(payload.ProjectID, payload.OwnerTaskID)); ok && meta.RecoverySandbox {
				return true
			}
		}
		if exited != nil {
			select {
			case <-exited:
				return ProjectSocketExists(payload.ProjectID, payload.OwnerTaskID)
			default:
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	return ProjectSocketExists(payload.ProjectID, payload.OwnerTaskID)
}

// SpawnDetachedProjectWorker spawns a background, detached project worker process that serves
// the project terminal PTY over a Unix domain socket bridge.
func SpawnDetachedProjectWorker(payload ProjectWorkerPayload, customBin string) (*exec.Cmd, error) {
	if payload.ProjectID == "" {
		return nil, errors.New("project_id is required")
	}

	// Self-heal the host before stacking another worker: harness processes
	// whose worker died (reparented to init) burn CPU on a dead PTY forever.
	ReapOrphanedTerminalHarnesses()

	// A previous spawn for this session may still be starting (slow host) or
	// wedged before its socket appeared. Adopt the starting worker instead
	// of stacking a second one on the same socket; only reap it when it
	// stayed alive without ever publishing a socket well past its boot
	// window, then fall through and spawn a replacement.
	if ProjectWorkerAlive(payload.ProjectID, payload.OwnerTaskID) && !ProjectSocketExists(payload.ProjectID, payload.OwnerTaskID) {
		if waitForProjectSocket(payload, 5*time.Second, nil) {
			return nil, nil
		}
		if ProjectWorkerAlive(payload.ProjectID, payload.OwnerTaskID) {
			_ = terminateScopedProjectWorker(ProjectSessionKey(payload.ProjectID, payload.OwnerTaskID))
		}
	}

	binPath := customBin
	if binPath == "" {
		if looked, err := exec.LookPath("cuan-runner"); err == nil {
			binPath = looked
		} else if lookedServer, err := exec.LookPath("cuan-server"); err == nil {
			binPath = lookedServer
		}
	}
	if binPath == "" {
		for _, cand := range []string{
			"/opt/cuan/current/bin/cuan-runner",
			"/opt/cuan/bin/cuan-runner",
			"bin/cuan-runner",
			"../../bin/cuan-runner",
			"../bin/cuan-runner",
			"/app/cuan-runner",
		} {
			if fi, err := os.Stat(cand); err == nil && !fi.IsDir() {
				if abs, absErr := filepath.Abs(cand); absErr == nil {
					binPath = abs
				} else {
					binPath = cand
				}
				break
			}
		}
	}
	if binPath == "" {
		if execPath, err := os.Executable(); err == nil && !strings.HasSuffix(execPath, ".test") {
			cand := filepath.Join(filepath.Dir(execPath), "cuan-runner")
			if fi, err := os.Stat(cand); err == nil && !fi.IsDir() {
				binPath = cand
			} else {
				binPath = execPath
			}
		}
	}
	if binPath == "" {
		return nil, errors.New("unable to resolve executable to spawn detached project worker")
	}

	workersDir := filepath.Join(socketDir(), "cuan-workers")
	_ = os.MkdirAll(workersDir, 0755)

	safeID := safeSocketNameRegex.ReplaceAllString(strings.TrimPrefix(strings.TrimSpace(payload.ProjectID), "project-term-"), "_")
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal payload: %w", err)
	}
	// Different sessions in one project can start together. Each launcher
	// must own its payload until its child is done with it.
	payloadHandle, err := os.CreateTemp(workersDir, "project-payload-"+safeID+"-*.json")
	if err != nil {
		return nil, fmt.Errorf("create project worker payload: %w", err)
	}
	payloadFile := payloadHandle.Name()
	_, writeErr := payloadHandle.Write(data)
	if err := errors.Join(writeErr, payloadHandle.Close()); err != nil {
		_ = os.Remove(payloadFile)
		return nil, fmt.Errorf("write project worker payload: %w", err)
	}

	logFile := filepath.Join(workersDir, fmt.Sprintf("project-%s.log", safeID))
	lf, err := os.OpenFile(logFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		_ = os.Remove(payloadFile)
		return nil, fmt.Errorf("open log file: %w", err)
	}

	workerArgs := []string{"worker-project", "--payload-file=" + payloadFile}
	var cmd *exec.Cmd
	scopeUnit := ""
	if WorkerScopeAvailability().Enabled {
		// Contain the worker and every agent/compiler process it spawns in one
		// transient scope so the host can cap its memory and kill the whole tree.
		scopeUnit = NewWorkerScopeUnit(WorkerScopeKindProject, filepath.Base(payloadFile))
		if scoped, scopedErr := StartWorkerInScope(scopeUnit, "", binPath, workerArgs, os.Environ(), lf, lf); scopedErr == nil {
			cmd = scoped
		}
	}
	if cmd == nil {
		cmd = exec.Command(binPath, workerArgs...)
		cmd.SysProcAttr = &syscall.SysProcAttr{
			Setsid: true, // Creates independent POSIX session detached from caller process tree
		}
		cmd.Stdout = lf
		cmd.Stderr = lf
		cmd.Env = os.Environ()

		if err := cmd.Start(); err != nil {
			_ = lf.Close()
			_ = os.Remove(payloadFile)
			return nil, fmt.Errorf("start detached project worker: %w", err)
		}
	}
	_ = lf.Close()
	// Asynchronously reap worker process on exit
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		_ = cmd.Wait()
		_ = os.Remove(payloadFile)
	}()

	// Wait for the socket to become active. On a loaded host the worker can
	// take well over the old 3s to boot its PTY and publish the socket; the
	// caller decides what a still-slow socket means based on worker
	// liveness, so wait long enough for a healthy-but-slow boot instead of
	// churning it.
	sockPath := ProjectSocketPath(payload.ProjectID, payload.OwnerTaskID)
	if !waitForProjectSocket(payload, 10*time.Second, exited) {
		log.Printf("[ProjectWorker] Notice: socket %s not yet responsive after 10s", sockPath)
	}

	return cmd, nil
}

// waitForPIDExit polls until pid no longer exists or the timeout elapses.
func waitForPIDExit(pid int, timeout time.Duration) bool {
	if pid <= 0 {
		return true
	}
	deadline := time.Now().Add(timeout)
	for {
		if err := syscall.Kill(pid, 0); err == syscall.ESRCH {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// signalWorkerGroupGracefully terminates a detached project worker's process
// group, giving the worker's own SIGTERM handler time to close its PTY child
// before escalating to SIGKILL. A fixed short grace SIGKILLed the worker
// mid-cleanup on every terminate: the PTY harness runs in its own session
// (creack/pty setsid), outside the worker's group, so it survived as an
// orphan reparented to init — one leaked, CPU-burning agent process per
// stop/refresh/replace, which saturated the production host.
func signalWorkerGroupGracefully(pid int) {
	if pid <= 0 {
		return
	}
	_ = syscall.Kill(-pid, syscall.SIGTERM)
	_ = syscall.Kill(pid, syscall.SIGTERM)
	if waitForPIDExit(pid, 3*time.Second) {
		return
	}
	_ = syscall.Kill(-pid, syscall.SIGKILL)
	_ = syscall.Kill(pid, syscall.SIGKILL)
}

// ProjectWorkerPID returns the pid recorded for the worker serving this
// session key (project-wide, or task-scoped when ownerTaskID is given), or 0
// when no live record exists.
func ProjectWorkerPID(projectID string, ownerTaskID ...string) int {
	key := ProjectSessionKey(projectID, ownerTaskID...)
	safeID := safeSocketNameRegex.ReplaceAllString(key, "_")
	pidFile := filepath.Join(socketDir(), "cuan-workers", fmt.Sprintf("project_%s.pid", safeID))
	data, err := os.ReadFile(pidFile)
	if err != nil {
		return 0
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		return 0
	}
	return pid
}

// ProjectWorkerAlive reports whether the recorded worker process still exists.
func ProjectWorkerAlive(projectID string, ownerTaskID ...string) bool {
	pid := ProjectWorkerPID(projectID, ownerTaskID...)
	if pid == 0 {
		return false
	}
	return syscall.Kill(pid, 0) != syscall.ESRCH
}

// TerminateProjectWorker terminates the detached project worker process if running and removes its socket.
// TerminateProjectWorker stops every terminal worker serving this project: the
// project-wide one and each task-scoped one. Callers ask to "stop this project's
// terminal", so leaving a scoped worker behind both leaks a process into the
// checkout and keeps a socket that a later attach would wrongly trust.
func TerminateProjectWorker(projectID string) error {
	if err := terminateScopedProjectWorker(ProjectSessionKey(projectID)); err != nil {
		return err
	}
	prefix := safeSocketNameRegex.ReplaceAllString(ProjectSessionKey(projectID)+"--", "_")
	if len(prefix) > 24 {
		prefix = prefix[:24]
	}
	entries, err := os.ReadDir(socketDir())
	if err != nil {
		return nil
	}
	// Actually stop each task-scoped worker, not just unlink its socket. Removing
	// only the .sock left the worker process (and its PTY) running, so a
	// "stopped" or "refreshed" terminal kept answering on a socket the next
	// attach would recreate. The pid record for a scoped worker is named
	// project_<safeID>.pid, matching the writer in startDetached.
	statusDir := filepath.Join(socketDir(), "cuan-workers")
	if pidEntries, perr := os.ReadDir(statusDir); perr == nil {
		for _, pe := range pidEntries {
			name := pe.Name()
			if !strings.HasPrefix(name, "project_") || !strings.HasSuffix(name, ".pid") {
				continue
			}
			safeID := strings.TrimSuffix(strings.TrimPrefix(name, "project_"), ".pid")
			if !strings.Contains(safeID, prefix) {
				continue
			}
			if data, rerr := os.ReadFile(filepath.Join(statusDir, name)); rerr == nil {
				if unitData, uErr := os.ReadFile(filepath.Join(statusDir, name+".scope")); uErr == nil {
					if unit := strings.TrimSpace(string(unitData)); unit != "" {
						_ = KillWorkerScope(unit)
					}
				}
				if pid, aerr := strconv.Atoi(strings.TrimSpace(string(data))); aerr == nil && pid > 0 && pid != os.Getpid() {
					signalWorkerGroupGracefully(pid)
				}
			}
			_ = os.Remove(filepath.Join(statusDir, name))
			_ = os.Remove(filepath.Join(statusDir, name+".scope"))
		}
	}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, "cuan-pty-") || !strings.HasSuffix(name, ".sock") || !strings.Contains(name, prefix) {
			continue
		}
		_ = os.Remove(filepath.Join(socketDir(), name))
	}
	return nil
}

// terminateScopedProjectWorker stops the worker serving exactly this session key.
func terminateScopedProjectWorker(key string) error {
	sessionKey := strings.TrimSpace(key)
	sockPath := SocketPath(sessionKey)

	statusDir := filepath.Join(socketDir(), "cuan-workers")
	// The pid record is named after the session key the worker serves, which is
	// unique per task; a project-wide and a task-scoped worker must not share it.
	safeID := safeSocketNameRegex.ReplaceAllString(sessionKey, "_")
	pidFile := filepath.Join(statusDir, fmt.Sprintf("project_%s.pid", safeID))
	payloadFile := filepath.Join(statusDir, fmt.Sprintf("project-payload-%s.json", safeID))
	if pidData, err := os.ReadFile(pidFile); err == nil {
		if unitData, uErr := os.ReadFile(pidFile + ".scope"); uErr == nil {
			if unit := strings.TrimSpace(string(unitData)); unit != "" {
				_ = KillWorkerScope(unit)
			}
		}
		if pid, pErr := strconv.Atoi(strings.TrimSpace(string(pidData))); pErr == nil && pid > 0 {
			caller := "unknown"
			if pc, file, line, ok := runtime.Caller(1); ok {
				fn := runtime.FuncForPC(pc)
				fnName := ""
				if fn != nil {
					fnName = fn.Name()
				}
				caller = fmt.Sprintf("%s:%d (%s)", filepath.Base(file), line, fnName)
			}
			logFile := filepath.Join(statusDir, fmt.Sprintf("%s.log", safeID))
			if lf, lErr := os.OpenFile(logFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644); lErr == nil {
				_, _ = fmt.Fprintf(lf, "%s [ProjectWorker] TerminateProjectWorker(%s) pid=%d called from %s\n",
					time.Now().Format("2006/01/02 15:04:05"), sessionKey, pid, caller)
				_ = lf.Close()
			}
			if pid == os.Getpid() {
				_ = syscall.Kill(pid, syscall.SIGTERM)
			} else {
				signalWorkerGroupGracefully(pid)
			}
		}
		_ = os.Remove(pidFile)
	}

	_ = os.Remove(payloadFile)
	_ = os.Remove(pidFile + ".scope")
	_ = os.Remove(projectWorkerMetaPath(sessionKey))
	_ = os.Remove(sockPath)
	return nil
}

// ProjectWorkerLogTail returns the last maxLines from the detached project worker log file.
func ProjectWorkerLogTail(projectID string, maxLines int) []string {
	if maxLines <= 0 {
		maxLines = 25
	}
	safeID := safeSocketNameRegex.ReplaceAllString(strings.TrimPrefix(strings.TrimSpace(projectID), "project-term-"), "_")
	if safeID == "" {
		return nil
	}
	logFile := filepath.Join(socketDir(), "cuan-workers", fmt.Sprintf("project-%s.log", safeID))
	data, err := os.ReadFile(logFile)
	if err != nil || len(data) == 0 {
		return nil
	}
	lines := strings.Split(strings.TrimRight(string(data), "\r\n"), "\n")
	if len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	return lines
}

// TerminateProjectWideWorker stops only the default terminal for this project.
func TerminateProjectWideWorker(projectID string) error {
	return terminateScopedProjectWorker(ProjectSessionKey(projectID))
}

// TerminateTaskScopedProjectWorker stops the worker serving one dedicated
// "Terminal ·" task, without disturbing the project-wide shell. Used when a
// runner build does not honour owner_task_id and publishes the project-wide
// socket instead: that worker would otherwise linger as an orphan.
func TerminateTaskScopedProjectWorker(projectID, ownerTaskID string) error {
	if strings.TrimSpace(projectID) == "" || strings.TrimSpace(ownerTaskID) == "" {
		return nil
	}
	key := ProjectSessionKey(projectID, ownerTaskID)
	// The worker records its pid as project_<safeID>.pid (see the writer in
	// startDetached), not <safeID>.pid. Reading the wrong name meant this
	// lookup always missed, so a dedicated terminal's worker was never
	// signalled: Stop marked the task cancelled and Refresh reconnected, but
	// the same shell (and its still-open stdin) kept answering.
	return terminateScopedProjectWorker(key)
}
