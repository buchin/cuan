package runner

import (
	"context"
	"errors"
	"fmt"
	"github.com/buchin/cuan/internal/taskprocess"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/buchin/agentrunner"
)

const projectVerifierOutputLimit = 12000
const projectVerifierTimeout = 5 * time.Minute
const projectVerifierMaxTimeout = 30 * time.Minute

type projectVerifierBuildEnvironmentKey struct{}
type projectVerifierActivityKey struct{}

func withProjectVerifierActivity(ctx context.Context, fn func()) context.Context {
	if fn == nil {
		return ctx
	}
	return context.WithValue(ctx, projectVerifierActivityKey{}, fn)
}

func projectVerifierActivityCallback(ctx context.Context) func() {
	fn, _ := ctx.Value(projectVerifierActivityKey{}).(func())
	return fn
}

// Native checks must reuse the build caches already leased for this execution,
// rather than falling back to the supervisor's unrelated HOME. Carry only build
// settings: task/provider credentials and project secrets are not inherited here.
func withProjectVerifierBuildEnvironment(ctx context.Context, settings map[string]string) context.Context {
	build := make(map[string]string)
	for _, key := range []string{"GOPATH", "GOMODCACHE", "GOCACHE", "GOENV", "GOTOOLCHAIN", "GOFLAGS", "GOMEMLIMIT", "GOTMPDIR", "NPM_CONFIG_CACHE", "COMPOSER_CACHE_DIR", "CUAN_TASK_ARTIFACTS_DIR"} {
		if value := settings[key]; value != "" {
			build[key] = value
		}
	}
	return context.WithValue(ctx, projectVerifierBuildEnvironmentKey{}, build)
}

type projectVerifierPHPBinKey struct{}

func projectVerifierBuildEnvironment(ctx context.Context) []string {
	build, _ := ctx.Value(projectVerifierBuildEnvironmentKey{}).(map[string]string)
	phpBin, _ := ctx.Value(projectVerifierPHPBinKey{}).(string)
	if len(build) == 0 && phpBin == "" {
		return nil
	}
	environment := make([]string, 0, len(os.Environ())+len(build)+1)
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if key == "PATH" && phpBin != "" {
			continue
		}
		if _, replaced := build[key]; !replaced {
			environment = append(environment, entry)
		}
	}
	for key, value := range build {
		environment = append(environment, key+"="+value)
	}
	if phpBin != "" {
		environment = append(environment, "PATH="+phpBin+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	return environment
}

// Keep the diagnostic tail bounded while a verifier is running, including
// simultaneous stdout/stderr. A noisy child cannot grow the runner's heap.
// Also retain a bounded excerpt of lines around failure markers (such as TAP
// "not ok" or Go "--- FAIL:") so large passing tails never hide the failing test.
const projectVerifierFailureLimit = 6000
const projectVerifierFailureContextLines = 14

type verifierOutputTail struct {
	mu              sync.Mutex
	data            []byte
	pendingLine     []byte
	failures        []byte
	failureTailLeft int
	lastActivity    atomic.Int64
	onActivity      func()
}

func isVerifierFailureMarker(line string) bool {
	trimmed := strings.TrimSpace(line)
	return strings.HasPrefix(trimmed, "not ok ") ||
		strings.HasPrefix(trimmed, "--- FAIL:") ||
		strings.HasPrefix(trimmed, "FAIL\t") ||
		strings.HasPrefix(trimmed, "FAIL ") ||
		strings.Contains(trimmed, "AssertionError") ||
		strings.Contains(trimmed, "ERR_ASSERTION") ||
		strings.HasPrefix(trimmed, "panic:") ||
		strings.HasPrefix(trimmed, "fatal error:")
}

func (b *verifierOutputTail) recordFailureLineLocked(line string) {
	if len(b.failures) >= projectVerifierFailureLimit {
		return
	}
	if isVerifierFailureMarker(line) {
		if len(b.failures) > 0 && b.failureTailLeft == 0 {
			b.failures = append(b.failures, "---\n"...)
		}
		b.failureTailLeft = projectVerifierFailureContextLines
	} else if b.failureTailLeft > 0 {
		b.failureTailLeft--
	} else {
		return
	}
	remaining := projectVerifierFailureLimit - len(b.failures)
	if remaining <= 0 {
		return
	}
	entry := line + "\n"
	if len(entry) > remaining {
		entry = entry[:remaining]
	}
	b.failures = append(b.failures, entry...)
}

func (b *verifierOutputTail) scanFailuresLocked(p []byte) {
	if len(b.failures) >= projectVerifierFailureLimit {
		b.pendingLine = nil
		return
	}
	for _, ch := range p {
		if ch == '\n' {
			b.recordFailureLineLocked(strings.TrimSuffix(string(b.pendingLine), "\r"))
			b.pendingLine = b.pendingLine[:0]
			if len(b.failures) >= projectVerifierFailureLimit {
				b.pendingLine = nil
				return
			}
			continue
		}
		if len(b.pendingLine) < 2048 {
			b.pendingLine = append(b.pendingLine, ch)
		}
	}
}

func (b *verifierOutputTail) Write(p []byte) (int, error) {
	b.lastActivity.Store(time.Now().UnixNano())
	if b.onActivity != nil {
		b.onActivity()
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(p)
	b.scanFailuresLocked(p)
	if b.data == nil {
		b.data = make([]byte, 0, projectVerifierOutputLimit)
	}
	if len(p) >= projectVerifierOutputLimit {
		b.data = append(b.data[:0], p[len(p)-projectVerifierOutputLimit:]...)
	} else {
		if excess := len(b.data) + len(p) - projectVerifierOutputLimit; excess > 0 {
			copy(b.data, b.data[excess:])
			b.data = b.data[:len(b.data)-excess]
		}
		b.data = append(b.data, p...)
	}
	return n, nil
}
func (b *verifierOutputTail) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.pendingLine) > 0 && len(b.failures) < projectVerifierFailureLimit {
		b.recordFailureLineLocked(strings.TrimSuffix(string(b.pendingLine), "\r"))
		b.pendingLine = nil
	}
	tail := string(b.data)
	if len(b.failures) == 0 {
		return tail
	}
	failures := strings.TrimSpace(string(b.failures))
	firstLine, _, _ := strings.Cut(failures, "\n")
	if firstLine != "" && strings.Contains(tail, firstLine) {
		return tail
	}
	return "=== Captured failure lines (preserved before tail) ===\n" + failures + "\n=== Output tail ===\n" + tail
}

func runProjectVerifierCommand(parent context.Context, root, command string, args ...string) verificationResult {
	return runProjectVerifierCommandEnvironment(parent, root, projectVerifierBuildEnvironment(parent), command, args...)
}

func runProjectVerifierCommandEnvironment(parent context.Context, root string, environment []string, command string, args ...string) verificationResult {
	return runProjectVerifierCommandWithWatchdog(parent, root, environment, projectVerifierTimeout, projectVerifierMaxTimeout, command, args...)
}

func runProjectVerifierCommandWithWatchdog(parent context.Context, root string, environment []string, idleTimeout, maxTimeout time.Duration, command string, args ...string) verificationResult {
	if maxTimeout <= 0 {
		maxTimeout = projectVerifierMaxTimeout
	}
	ctx, cancel := context.WithTimeout(parent, maxTimeout)
	defer cancel()
	// Go leaves its work directory behind when the compiler tree is killed.
	// Own that scratch space per command; keep shared build/module caches intact.
	buildScratch, err := os.MkdirTemp("", "cuan-native-build-")
	if err != nil {
		return verificationResult{Error: "Project verifier temporary directory could not be prepared"}
	}
	defer os.RemoveAll(buildScratch)
	if environment == nil {
		environment = os.Environ()
	}
	environment = append(append([]string(nil), environment...), "GOTMPDIR="+buildScratch)
	executable := command
	if phpBin, _ := parent.Value(projectVerifierPHPBinKey{}).(string); command == "php" && phpBin != "" {
		executable = filepath.Join(phpBin, "php")
	}
	if gate := os.Getenv(taskprocess.GoBuildGateDirEnv); command == "go" && filepath.IsAbs(gate) {
		executable = filepath.Join(gate, "go")
	}
	cmd := exec.CommandContext(ctx, executable, args...)
	cmd.Dir = root
	cmd.Env = taskprocess.WithGoBuildGate(environment)
	// A repository script normally spawns test/compiler children. Killing only
	// the shell leaves those children alive and their inherited pipes open.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return os.ErrProcessDone
		}
		return agentrunner.KillProcessTree(cmd.Process.Pid)
	}
	cmd.WaitDelay = 500 * time.Millisecond
	output := verifierOutputTail{onActivity: projectVerifierActivityCallback(parent)}
	output.lastActivity.Store(time.Now().UnixNano())
	cmd.Stdout = &output
	cmd.Stderr = &output

	var stalled atomic.Bool
	if err := cmd.Start(); err != nil {
		summary := fmt.Sprintf("Project verification: %s %s (exit %d)\n%s", filepath.Base(command), strings.Join(args, " "), -1, strings.TrimSpace(output.String()))
		return verificationResult{Summary: summary + "\nNative verifier result: Project verifier could not start", Error: "Project verifier could not start"}
	}
	done := make(chan struct{})
	if idleTimeout > 0 {
		poll := min(idleTimeout/4, 5*time.Second)
		if poll <= 0 {
			poll = 20 * time.Millisecond
		}
		rootPID := cmd.Process.Pid
		go func() {
			ticker := time.NewTicker(poll)
			defer ticker.Stop()
			var countedTicks uint64
			countedInit := false
			for {
				select {
				case <-done:
					return
				case <-ctx.Done():
					return
				case <-ticker.C:
					// Silent is not the same as stalled: a verifier tree
					// that keeps consuming CPU (compiling a large test
					// binary, for example) is making progress even when
					// it prints nothing.
					if total, ok := processTreeCPU(rootPID); ok {
						if !countedInit {
							countedTicks, countedInit = total, true
						} else if total >= countedTicks+projectVerifierCPUProgressTicks {
							countedTicks = total
							output.lastActivity.Store(time.Now().UnixNano())
						}
					}
					if time.Since(time.Unix(0, output.lastActivity.Load())) >= idleTimeout {
						stalled.Store(true)
						cancel()
						return
					}
				}
			}
		}()
	}

	err = cmd.Wait()
	close(done)
	// Also clean up descendants left behind by an exited verifier script.
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	exitCode := -1
	if cmd.ProcessState != nil {
		exitCode = cmd.ProcessState.ExitCode()
	}
	summary := fmt.Sprintf("Project verification: %s %s (exit %d)\n%s", filepath.Base(command), strings.Join(args, " "), exitCode, strings.TrimSpace(output.String()))
	if err != nil {
		if exitCode == 0 {
			summary = strings.Replace(summary, "Project verification:", "Project verification incomplete:", 1)
		}
		reason := "Project verification failed"
		timedOut := false
		switch {
		case errors.Is(parent.Err(), context.DeadlineExceeded):
			reason = "Project verification stopped at the task deadline"
		case errors.Is(parent.Err(), context.Canceled):
			reason = "Project verification canceled"
		case stalled.Load():
			reason = fmt.Sprintf("Project verification stalled after %s without output", idleTimeout.Round(time.Second))
			timedOut = true
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			reason = fmt.Sprintf("Project verification timed out after %s safety ceiling", maxTimeout.Round(time.Second))
			timedOut = true
		case errors.Is(err, exec.ErrWaitDelay):
			reason = "Project verifier exited without closing child output"
		case cmd.ProcessState == nil:
			reason = "Project verifier could not start"
		}
		return verificationResult{Summary: summary + "\nNative verifier result: " + reason, Error: reason, TimedOut: timedOut}
	}
	return verificationResult{Passed: true, Summary: summary}
}
