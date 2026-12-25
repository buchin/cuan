package taskoutput

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/task"
	"github.com/buchin/cuan/internal/terminal"
)

// OutputANSI matches ANSI CSI escape sequences in terminal output.
var OutputANSI = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]`)

// Recorder retains bounded, redacted complete lines across restarts.
type Recorder struct {
	mu             sync.Mutex
	service        *task.Service
	attemptID      string
	pending        []byte
	skipping       bool
	Secrets        []string
	failed         bool
	quotaTail      string
	quotaDetected  bool
	OnQuota        func()
	regionDetected bool
	OnRegion       func()
	rawBytes       int64
	savedLines     int
	droppedLines   int
}

// NewRecorder creates a Recorder bound to an attempt ID.
func NewRecorder(s *task.Service, id string) *Recorder {
	r := &Recorder{service: s, attemptID: id}
	for _, entry := range os.Environ() {
		key, value, ok := strings.Cut(entry, "=")
		if ok && terminal.IsSensitiveKey(key) && len(value) >= 4 {
			r.Secrets = append(r.Secrets, value)
		}
	}
	return r
}

// Append ingests a raw PTY chunk, detecting quota/location signals and saving complete lines.
func (r *Recorder) Append(chunk []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rawBytes += int64(len(chunk))
	if !r.quotaDetected && !r.regionDetected {
		r.quotaTail += string(chunk)
		if len(r.quotaTail) > 8192 {
			r.quotaTail = r.quotaTail[len(r.quotaTail)-8192:]
		}
		plain := strings.Join(strings.Fields(OutputANSI.ReplaceAllString(r.quotaTail, "")), " ")
		if strings.Contains(plain, "⚠ Individual quota reached.") && strings.Contains(plain, "Please upgrade your subscription") {
			r.quotaDetected = true
			if r.OnQuota != nil {
				go r.OnQuota()
			}
		}
		if strings.Contains(plain, "⚠ FAILED_PRECONDITION (code 400): User location is not supported for the API use.") {
			r.regionDetected = true
			if r.OnRegion != nil {
				go r.OnRegion()
			}
		}
	}
	lines := []string{}
	for _, c := range chunk {
		if c == '\n' {
			if r.skipping {
				lines = append(lines, "[Output line too long; not saved]")
			} else {
				lines = append(lines, string(r.pending))
			}
			r.pending = r.pending[:0]
			r.skipping = false
			continue
		}
		if r.skipping {
			continue
		}
		if len(r.pending) >= 8192 {
			r.pending = r.pending[:0]
			r.skipping = true
			continue
		}
		r.pending = append(r.pending, c)
	}
	r.save(lines)
}

// Flush persists any trailing partial line or records that output was non-retainable.
func (r *Recorder) Flush() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.pending) > 0 && !r.skipping {
		r.save([]string{string(r.pending)})
	}
	r.pending = nil
	if r.savedLines == 0 && r.rawBytes > 0 {
		r.save([]string{fmt.Sprintf("[cuan-terminal] %d bytes of terminal output were not retainable as text (%d line(s) dropped)", r.rawBytes, r.droppedLines)})
	}
}

// Eventf records one redacted lifecycle line immediately.
func (r *Recorder) Eventf(format string, args ...any) {
	if r == nil || r.service == nil || r.attemptID == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	line := agent.MaskSecrets("[cuan-terminal] "+fmt.Sprintf(format, args...), r.Secrets)
	r.save([]string{line})
}

func (r *Recorder) save(lines []string) {
	logs := []task.LogRecord{}
	for _, line := range lines {
		line = agent.MaskSecrets(line, r.Secrets)
		if cleaned := strings.TrimSpace(task.CleanTerminalStatusLine(line)); cleaned != "" {
			line = cleaned
		} else if strings.ContainsAny(line, "\x1b\x07") {
			r.droppedLines++
			continue
		}
		logs = append(logs, task.LogRecord{AttemptID: r.attemptID, Stream: "stdout", Line: line, LoggedAt: time.Now().UTC()})
	}
	if len(logs) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := r.service.AppendAttemptLogs(ctx, r.attemptID, logs, 1000); err != nil {
		r.failed = true
	} else {
		r.savedLines += len(logs)
	}
}

// FailureNote returns a user-facing diagnostic note when quota, region, or save errors occurred.
func (r *Recorder) FailureNote() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.regionDetected {
		return "The AI provider reported a location restriction. The run was stopped; inspect saved progress before continuing approved work with an allowed model route."
	}
	if r.quotaDetected {
		return "The AI provider reported a usage limit. The run was stopped; inspect saved progress and uncertain effects before continuing unfinished approved work."
	}
	if r.failed {
		return "Some output could not be saved. Review the work before accepting this task."
	}
	return ""
}

// RecordQuotaCooldown records the parsed quota cooldown window for the account/model.
func (r *Recorder) RecordQuotaCooldown(owner, accountID, model string) error {
	r.mu.Lock()
	plain := strings.Join(strings.Fields(OutputANSI.ReplaceAllString(r.quotaTail, "")), " ")
	r.mu.Unlock()
	duration, reset, _ := agent.ParseProviderQuotaResetDuration(plain)
	if model == "" {
		return agent.RecordProviderAutoRouteQuotaWithDuration(owner, accountID, duration, reset)
	}
	return agent.RecordProviderModelQuotaWithDuration(owner, accountID, model, duration)
}
