package deploycoord

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"github.com/buchin/cuan/internal/terminal"
)

const detachedOutputTailLimit = 8000

// DetachedJobRecord persists an in-flight deploy job so it survives a
// cuan-server restart and can be reconciled on startup.
type DetachedJobRecord struct {
	ID         string    `json:"id"`
	Job        Job       `json:"job"`
	PID        int       `json:"pid,omitempty"`
	ScopeUnit  string    `json:"scope_unit,omitempty"`
	StartedAt  time.Time `json:"started_at"`
	JobPath    string    `json:"job_path"`
	EnvPath    string    `json:"env_path,omitempty"`
	LogPath    string    `json:"log_path"`
	ResultPath string    `json:"result_path"`
}

// DetachedJobResult is written atomically by the detached deploy-worker upon
// completion so the active cuan-server can replay success/failure callbacks.
type DetachedJobResult struct {
	ExitCode   int       `json:"exit_code"`
	Error      string    `json:"error,omitempty"`
	OutputTail string    `json:"output_tail,omitempty"`
	FinishedAt time.Time `json:"finished_at"`
}

func writeJSONAtomic(path string, value any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func readJSONFile(path string, out any) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

func readTail(path string, limit int) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return ""
	}
	if info.Size() > int64(limit) {
		_, _ = f.Seek(info.Size()-int64(limit), io.SeekStart)
	}
	raw, _ := io.ReadAll(f)
	return strings.TrimSpace(string(raw))
}

func pidAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func detachedJobID(job Job) string {
	sha := job.CommitSHA
	if len(sha) > 12 {
		sha = sha[:12]
	}
	if sha == "" {
		sha = "head"
	}
	return fmt.Sprintf("%s-%s-%d", safeFileSegment(job.ProjectID), safeFileSegment(sha), time.Now().UTC().UnixNano())
}

func safeFileSegment(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return "unknown"
	}
	var b strings.Builder
	for _, r := range v {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

// RunCLI executes the detached deploy-worker subcommand (`cuan-server deploy-worker --job <path>`).
func RunCLI(args []string) int {
	fs := flag.NewFlagSet("deploy-worker", flag.ContinueOnError)
	jobPath := fs.String("job", "", "Path to detached deploy job JSON file")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*jobPath) == "" {
		fmt.Fprintln(os.Stderr, "deploy-worker requires --job <path>")
		return 2
	}
	if err := RunDetachedWorker(*jobPath); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

func workerPIDPath(jobPath string) string {
	if strings.TrimSpace(jobPath) == "" {
		return ""
	}
	return jobPath + ".worker.pid"
}

func readWorkerPID(jobPath string) int {
	p := workerPIDPath(jobPath)
	if p == "" {
		return 0
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return 0
	}
	var pid int
	_, _ = fmt.Sscanf(strings.TrimSpace(string(raw)), "%d", &pid)
	return pid
}

// RunDetachedWorker executes a persisted deploy job in its own process session
// and atomically records the result file.
func RunDetachedWorker(jobPath string) error {
	var rec DetachedJobRecord
	if err := readJSONFile(jobPath, &rec); err != nil {
		return fmt.Errorf("read detached deploy job: %w", err)
	}
	if pidFile := workerPIDPath(jobPath); pidFile != "" {
		_ = os.WriteFile(pidFile, []byte(fmt.Sprintf("%d\n", os.Getpid())), 0o600)
	}
	if rec.EnvPath != "" {
		var savedEnv []string
		if err := readJSONFile(rec.EnvPath, &savedEnv); err == nil {
			for _, entry := range savedEnv {
				if k, v, ok := strings.Cut(entry, "="); ok && k != "" {
					_ = os.Setenv(k, v)
				}
			}
		}
		_ = os.Remove(rec.EnvPath)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Minute)
	defer cancel()

	c := New()
	execErr := c.executeInProcess(ctx, rec.Job)
	res := DetachedJobResult{
		FinishedAt: time.Now().UTC(),
		OutputTail: readTail(rec.LogPath, detachedOutputTailLimit),
	}
	if execErr != nil {
		res.ExitCode = 1
		res.Error = execErr.Error()
	}
	if rec.ResultPath != "" {
		if writeErr := writeJSONAtomic(rec.ResultPath, res); writeErr != nil {
			return fmt.Errorf("write detached deploy result: %w", writeErr)
		}
	}
	return execErr
}

// StartDetached persists job metadata and starts `binaryPath deploy-worker --job <path>`
// inside a new session (Setsid: true) so restarting cuan-server never kills the deploy.
func StartDetached(stateDir, binaryPath string, job Job) (*DetachedJobRecord, error) {
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return nil, err
	}
	if strings.TrimSpace(binaryPath) == "" {
		exe, err := os.Executable()
		if err != nil {
			return nil, fmt.Errorf("resolve executable for deploy-worker: %w", err)
		}
		binaryPath = exe
	}
	id := detachedJobID(job)
	jobPath := filepath.Join(stateDir, id+".job.json")
	envPath := filepath.Join(stateDir, id+".env.json")
	logPath := filepath.Join(stateDir, id+".log")
	resultPath := filepath.Join(stateDir, id+".result.json")
	rec := &DetachedJobRecord{
		ID:         id,
		Job:        job,
		StartedAt:  time.Now().UTC(),
		JobPath:    jobPath,
		EnvPath:    envPath,
		LogPath:    logPath,
		ResultPath: resultPath,
	}
	if err := writeJSONAtomic(envPath, os.Environ()); err != nil {
		return nil, err
	}
	if err := writeJSONAtomic(jobPath, rec); err != nil {
		_ = os.Remove(envPath)
		return nil, err
	}
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		_ = os.Remove(envPath)
		_ = os.Remove(jobPath)
		return nil, err
	}
	defer logFile.Close()

	command, args, scopeUnit := buildDetachedWorkerCommand(id, binaryPath, jobPath)
	rec.ScopeUnit = scopeUnit
	cmd := exec.Command(command, args...)
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.Stdin = bytes.NewReader(nil)
	cmd.Env = os.Environ()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		_ = os.Remove(envPath)
		_ = os.Remove(jobPath)
		_ = os.Remove(logPath)
		return nil, fmt.Errorf("start detached deploy-worker: %w", err)
	}
	rec.PID = cmd.Process.Pid
	_ = writeJSONAtomic(jobPath, rec)
	// Release parent handle so the detached worker continues undisturbed if
	// cuan-server stops or restarts while the deploy is running.
	_ = cmd.Process.Release()
	log.Printf("[DeployCoordinator] Started detached deploy-worker pid=%d scope=%q project=%s task=%s job=%s",
		rec.PID, rec.ScopeUnit, job.ProjectID, job.TaskID, rec.ID)
	return rec, nil
}

// buildDetachedWorkerCommand wraps the detached deploy-worker inside a
// transient systemd scope when available so restarts of cuan-server.service
// (KillMode=control-group) never terminate an in-flight deploy. Credentials
// are passed via the 0600 env file rather than argv.
func buildDetachedWorkerCommand(jobID, binaryPath, jobPath string) (string, []string, string) {
	return buildDetachedWorkerCommandWithConfig(terminal.WorkerScopeAvailability(), jobID, binaryPath, jobPath)
}

func buildDetachedWorkerCommandWithConfig(cfg terminal.WorkerScopeConfig, jobID, binaryPath, jobPath string) (string, []string, string) {
	workerArgs := []string{"deploy-worker", "--job", jobPath}
	if !cfg.Enabled {
		return binaryPath, workerArgs, ""
	}
	unit := terminal.NewWorkerScopeUnit("deploy", jobID)
	command := "systemd-run"
	argv := make([]string, 0, 16)
	if cfg.UseSudo {
		command = "sudo"
		argv = append(argv, "-n", "systemd-run")
	}
	argv = append(argv,
		"--scope",
		"--quiet",
		"--collect",
		"--unit="+unit,
		"--slice="+cfg.Slice,
	)
	if cfg.UseSudo {
		argv = append(argv, fmt.Sprintf("--uid=%d", cfg.UID), fmt.Sprintf("--gid=%d", cfg.GID))
	}
	argv = append(argv, "--", binaryPath)
	argv = append(argv, workerArgs...)
	return command, argv, unit
}

// WaitDetached polls a detached worker's result file and PID until completion
// or context cancellation. Cancelling ctx stops watching without killing the worker.
func WaitDetached(ctx context.Context, rec *DetachedJobRecord) (*DetachedJobResult, error) {
	if rec == nil {
		return nil, errors.New("nil detached deploy job record")
	}
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()
	for {
		var res DetachedJobResult
		if err := readJSONFile(rec.ResultPath, &res); err == nil {
			return &res, nil
		}
		if !pidAlive(rec.PID) && !pidAlive(readWorkerPID(rec.JobPath)) {
			// Give the filesystem a brief grace window in case the worker exited
			// right while atomically renaming result.json (or handing off via systemd-run).
			for i := 0; i < 3; i++ {
				if err := readJSONFile(rec.ResultPath, &res); err == nil {
					return &res, nil
				}
				time.Sleep(200 * time.Millisecond)
			}
			if err := readJSONFile(rec.ResultPath, &res); err == nil {
				return &res, nil
			}
			tail := readTail(rec.LogPath, detachedOutputTailLimit)
			errMsg := "detached deploy-worker exited without writing result"
			if tail != "" {
				errMsg += ": " + tail
			}
			return &DetachedJobResult{
				ExitCode:   1,
				Error:      errMsg,
				OutputTail: tail,
				FinishedAt: time.Now().UTC(),
			}, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ticker.C:
		}
	}
}

// CleanupDetachedJob removes persisted job, log, and result files after the
// outcome has been delivered to callbacks.
func CleanupDetachedJob(rec *DetachedJobRecord) {
	if rec == nil {
		return
	}
	_ = os.Remove(rec.JobPath)
	if pidFile := workerPIDPath(rec.JobPath); pidFile != "" {
		_ = os.Remove(pidFile)
	}
	if rec.EnvPath != "" {
		_ = os.Remove(rec.EnvPath)
	}
	_ = os.Remove(rec.LogPath)
	_ = os.Remove(rec.ResultPath)
}

// ListDetachedJobs returns all persisted detached deploy jobs in stateDir.
func ListDetachedJobs(stateDir string) ([]*DetachedJobRecord, error) {
	entries, err := os.ReadDir(stateDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var out []*DetachedJobRecord
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".job.json") {
			continue
		}
		path := filepath.Join(stateDir, entry.Name())
		var rec DetachedJobRecord
		if err := readJSONFile(path, &rec); err != nil {
			log.Printf("[DeployCoordinator] Skipping unreadable detached job %s: %v", path, err)
			continue
		}
		out = append(out, &rec)
	}
	return out, nil
}
