package runner

import (
	"bufio"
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
	"sync/atomic"
	"syscall"
	"time"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/task"
	"github.com/buchin/cuan/internal/taskprocess"
)

func (r *Runner) executeCLIHarness(ctx context.Context, attemptID, binPath string, args []string, workingDir string, env map[string]string, timeout time.Duration, count *int64) (*agent.ExecutionResult, error) {
	return r.executeCLIHarnessWithIdle(ctx, attemptID, binPath, args, workingDir, env, timeout, task.ProgressIdleTimeout(), count)
}

func (r *Runner) executeCLIHarnessWithIdle(ctx context.Context, attemptID, binPath string, args []string, workingDir string, env map[string]string, timeout, idleTimeout time.Duration, count *int64) (*agent.ExecutionResult, error) {
	cmdCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(cmdCtx, binPath, args...)
	cmd.Dir = workingDir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			return cmd.Process.Kill()
		}
		return nil
	}
	var envList []string
	for k, v := range env {
		envList = append(envList, fmt.Sprintf("%s=%s", k, v))
	}
	cmd.Env = taskprocess.WithGoBuildGate(append(os.Environ(), envList...))

	var (
		output             bytes.Buffer
		assistantText      strings.Builder
		readableLog        strings.Builder
		streamed           int64
		batch              []string
		batchMu            sync.Mutex
		lastProgress       atomic.Int64
		lastOutputProgress atomic.Int64
		stalled            atomic.Bool
		// sawWorkOutput latches on the first streamed line; the initial
		// touchOutputProgress below only arms the clocks and must not set it.
		sawWorkOutput atomic.Bool
	)
	touchProgress := func() {
		lastProgress.Store(time.Now().UnixNano())
	}
	touchOutputProgress := func() {
		now := time.Now().UnixNano()
		lastProgress.Store(now)
		lastOutputProgress.Store(now)
	}
	touchOutputProgress()
	// One flush per contiguous burst keeps the terminal live without one HTTP
	// round-trip per line, which a chatty harness would otherwise turn into a log
	// flood. The progress clock advances per batch for the same reason.
	flushBatch := func() {
		batchMu.Lock()
		// Assistant text is emitted between events, so the flush order keeps the
		// stream readable: prose first, then the activity that followed it.
		var pending []string
		if assistantText.Len() > 0 {
			if text := strings.TrimSpace(assistantText.String()); text != "" {
				pending = append(pending, text)
			}
			assistantText.Reset()
		}
		pending = append(pending, batch...)
		batch = nil
		batchMu.Unlock()
		if len(pending) == 0 {
			return
		}
		r.recordAttemptActivity(attemptID)
		atomic.AddInt64(count, int64(len(pending)))
		r.streamOutputLogs(ctx, attemptID, strings.Join(pending, "\n"), "")
	}
	streamLine := func(line string) {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" {
			return
		}
		// A harness may emit a machine event stream (CommandCode's
		// --output-format json). Persist the readable projection, never raw JSON.
		rendered, streamedText := renderHarnessStreamLine(line)
		if streamedText {
			// Assistant text usually arrives one delta per token. Persisting each
			// delta as its own log line would flood the terminal, so accumulate
			// them and keep the buffer truthful for the completion fallback.
			batchMu.Lock()
			assistantText.WriteString(rendered)
			readableLog.WriteString(rendered)
			batchMu.Unlock()
			atomic.AddInt64(&streamed, 1)
			return
		}
		line = rendered
		if strings.TrimSpace(line) == "" {
			return
		}
		batchMu.Lock()
		readableLog.WriteString(line + "\n")
		batch = append(batch, line)
		size := len(batch)
		batchMu.Unlock()
		atomic.AddInt64(&streamed, 1)
		if size >= 20 {
			flushBatch()
		}
	}

	start := time.Now()
	cmdStdout, pipeErr := cmd.StdoutPipe()
	if pipeErr != nil {
		return nil, fmt.Errorf("capture harness stdout: %w", pipeErr)
	}
	cmd.Stderr = cmd.Stdout

	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start harness %s: %w", filepath.Base(binPath), err)
	}
	LowerAgentPriority(cmd.Process.Pid)
	guardrail := StartAgentMemoryGuardrail(cmdCtx, cmd.Process.Pid, AgentMaxRSSMB(), func(detail string) {
		r.streamLogLine(ctx, attemptID, "system", "Agent memory guardrail: "+detail+". Stopping this attempt to keep the shared host responsive.")
	})

	readDone := make(chan struct{})
	watchdogDone := make(chan struct{})
	go func() {
		defer close(watchdogDone)
		if idleTimeout <= 0 {
			return
		}
		ticker := time.NewTicker(idleWatchdogPollInterval(idleTimeout))
		defer ticker.Stop()
		var prevChildCPU uint64
		var lastChildCheck time.Time
		for {
			select {
			case <-readDone:
				return
			case <-cmdCtx.Done():
				return
			case <-ticker.C:
				silent := time.Since(time.Unix(0, lastProgress.Load()))
				outputSilent := time.Since(time.Unix(0, lastOutputProgress.Load()))
				if ceiling := cpuSilenceCeiling(idleTimeout); ceiling > 0 && outputSilent >= ceiling {
					stalled.Store(true)
					r.streamLogLine(ctx, attemptID, "system", fmt.Sprintf("No new work output for %v; stopping this attempt so saved progress can continue on the next one.", outputSilent.Round(time.Second)))
					cancel()
					return
				}
				if cmd.Process != nil && silent >= 15*time.Second && time.Since(lastChildCheck) >= 15*time.Second {
					lastChildCheck = time.Now()
					childCPU, childCount := descendantCPUTicks(cmd.Process.Pid)
					credit, next := childCPUCredit(prevChildCPU, childCPU, childCount)
					prevChildCPU = next
					if credit {
						touchProgress()
						continue
					}
				}
				if silent < idleTimeout {
					continue
				}
				stalled.Store(true)
				r.streamLogLine(ctx, attemptID, "system", fmt.Sprintf("No new work output for %v; stopping this attempt so saved progress can continue on the next one.", silent.Round(time.Second)))
				cancel()
				return
			}
		}
	}()

	reader := bufio.NewReaderSize(cmdStdout, 32*1024)
	// A slow harness that prints one line a minute must still appear live; the
	// batch threshold alone would hold it until exit. Tick while reading.
	flushTicker := time.NewTicker(1200 * time.Millisecond)
	defer flushTicker.Stop()
	go func() {
		for {
			select {
			case <-readDone:
				return
			case <-ctx.Done():
				return
			case <-flushTicker.C:
				flushBatch()
			}
		}
	}()
	var readErr error
	for {
		line, err := reader.ReadString('\n')
		if line != "" {
			sawWorkOutput.Store(true)
			touchOutputProgress()
			output.WriteString(line)
			streamLine(line)
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				readErr = err
			}
			break
		}
	}
	close(readDone)
	<-watchdogDone
	flushBatch()

	waitErr := cmd.Wait()
	// A machine event stream is not a result the caller can read: return the
	// readable projection so completion logging and the no-live-output fallback
	// never dump raw NDJSON into the task or the report.
	stdoutText := output.String()
	if readable := strings.TrimSpace(readableLog.String()); readable != "" {
		stdoutText = readable
	}
	exitCode := 0
	if waitErr != nil {
		if exitErr, ok := waitErr.(*exec.ExitError); ok {
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = 1
		}
	} else if readErr != nil {
		exitCode = 1
	}
	if waitErr != nil && stalled.Load() {
		return &agent.ExecutionResult{
			Status:        "STALLED",
			ExitCode:      exitCode,
			Stdout:        stdoutText,
			Error:         task.ProgressStalledMessage,
			Duration:      time.Since(start),
			SawWorkOutput: sawWorkOutput.Load(),
		}, nil
	}
	if detail, tripped := guardrail.Tripped(); tripped {
		return &agent.ExecutionResult{
			Status:   "FAILED",
			ExitCode: exitCode,
			Stdout:   stdoutText,
			Error:    AgentMemoryGuardrailFailure(detail),
			Duration: time.Since(start),
		}, nil
	}
	status := "SUCCESS"
	if exitCode != 0 {
		status = "FAILED"
	}
	if exitCode == 0 && readErr == nil && atomic.LoadInt64(&streamed) == 0 {
		// Extremely small runtimes may print without a trailing newline.
		if remainder := strings.TrimSpace(output.String()); remainder != "" {
			streamLine(remainder)
			flushBatch()
		}
	}
	if status == "FAILED" && cmdCtx.Err() == nil && agent.IsQuotaRefusal(stdoutText) {
		// A non-PTY harness reports a usage limit as an ordinary non-zero exit
		// with the reason on the stream (CommandCode exits 5 with a 429
		// "reached your 5-hour usage limit" run_error). Treating that as a plain
		// failure cooled down nothing: the account stayed "verified", every
		// follow-up attempt relaunched into the same wall, and the room showed
		// a run of provider failures with no cause. Classify it as quota so the
		// caller cools the route down and names the reset instead.
		result := &agent.ExecutionResult{
			Status:   "QUOTA_LIMITED",
			ExitCode: 75,
			Stdout:   stdoutText,
			Error:    "Provider quota is limited.",
			Duration: time.Since(start),
		}
		if _, reset, ok := agent.ParseProviderQuotaResetDuration(stdoutText); ok && reset != "" {
			result.Error += " Resets in " + reset + "."
		}
		return result, nil
	}
	return &agent.ExecutionResult{
		Status:        status,
		ExitCode:      exitCode,
		Stdout:        stdoutText,
		Duration:      time.Since(start),
		SawWorkOutput: sawWorkOutput.Load(),
	}, nil
}

// sanitizeTerminalTranscript turns a raw PTY transcript into text fit for a
// report: control sequences removed, trailing blanks trimmed. Screen-addressed
// TUIs emit cursor movement and colour frames that are meaningless outside a
// terminal.
func sanitizeTerminalTranscript(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	probe := &ptyDiagnosticCollector{}
	lines, _ := probe.Feed(raw)
	if extra := probe.Flush(); len(extra) > 0 {
		lines = append(lines, extra...)
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}
