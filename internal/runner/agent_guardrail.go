package runner

import (
	"context"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/buchin/cuan/internal/terminal"
)

const (
	// DefaultAgentMaxRSSMB stops an agent process that grows past 4 GiB. On a host
	// that also serves the web app, an unbounded agent would push the server into
	// swap before the kernel OOM killer picked a victim.
	DefaultAgentMaxRSSMB = 4096
	// DefaultAgentNice lowers an agent execution behind the web server. Children
	// inherit it, so a long build or model turn cannot starve HTTP handlers.
	DefaultAgentNice = 10
	// AgentMemoryGuardrailPrefix names the failure so it is not mistaken for a
	// platform interruption and retried automatically.
	AgentMemoryGuardrailPrefix = "The agent process exceeded the memory guardrail"
)

// agentGuardrailInterval is a variable so tests can shorten the sampling window.
var agentGuardrailInterval = 5 * time.Second

// AgentMaxRSSMB reads CUAN_AGENT_MAX_RSS_MB. Zero or a negative value disables
// the guardrail; anything unreadable keeps the default.
func AgentMaxRSSMB() int {
	if value := strings.TrimSpace(os.Getenv("CUAN_AGENT_MAX_RSS_MB")); value != "" {
		if parsed, err := strconv.Atoi(value); err == nil {
			return parsed
		}
	}
	return DefaultAgentMaxRSSMB
}

// AgentNice reads CUAN_AGENT_NICE. Zero disables the priority change.
func AgentNice() int {
	if value := strings.TrimSpace(os.Getenv("CUAN_AGENT_NICE")); value != "" {
		if parsed, err := strconv.Atoi(value); err == nil {
			return parsed
		}
	}
	return DefaultAgentNice
}

func sameGuardedProcess(pid int, expectedStartTime uint64) bool {
	current, err := terminal.GetProcessStartTime(pid)
	return err == nil && current == expectedStartTime
}

// LowerAgentPriority gives interactive server work a head start over a long
// agent execution. Raising niceness is always permitted for an owned process, so
// a failure here is only logged.
func LowerAgentPriority(pid int) {
	nice := AgentNice()
	if pid <= 0 || nice <= 0 {
		return
	}
	if err := syscall.Setpriority(syscall.PRIO_PROCESS, pid, nice); err != nil && err != syscall.EPERM && err != syscall.ESRCH {
		log.Printf("[AgentGuardrail] could not lower priority for pid %d: %v", pid, err)
	}
}

type agentMemoryGuardrail struct {
	limitMB int
	hit     atomic.Bool
	detail  atomic.Value
}

// Tripped reports the first breach, with the measured usage for the failure text.
func (g *agentMemoryGuardrail) Tripped() (string, bool) {
	if g == nil || !g.hit.Load() {
		return "", false
	}
	detail, _ := g.detail.Load().(string)
	return detail, true
}

// StartAgentMemoryGuardrail samples the agent process tree and stops the whole
// group when it grows past limitMB. A guardrail is a hard stop, not a warning:
// by the time one process is that large the host is already under pressure.
func StartAgentMemoryGuardrail(ctx context.Context, pid, limitMB int, report func(string)) *agentMemoryGuardrail {
	guardrail := &agentMemoryGuardrail{limitMB: limitMB}
	if pid <= 0 || limitMB <= 0 {
		return guardrail
	}
	startTime, startErr := terminal.GetProcessStartTime(pid)
	limitBytes := uint64(limitMB) * 1024 * 1024
	go func() {
		ticker := time.NewTicker(agentGuardrailInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				// Stop once the guarded process is gone. A liveness check alone is
				// insufficient: the kernel can reuse the PID between samples, making
				// an unrelated process look like the guarded agent.
				if _, _, err := terminal.GetProcessRSS(pid); err != nil {
					return
				}
				if startErr == nil {
					if !sameGuardedProcess(pid, startTime) {
						return
					}
				}
				total, comm := agentTreeRSS(pid)
				if total <= limitBytes {
					continue
				}
				detail := fmt.Sprintf("%s used %d MB, above the %d MB limit", comm, total/(1024*1024), limitMB)
				guardrail.detail.Store(detail)
				guardrail.hit.Store(true)
				log.Printf("[AgentGuardrail] %s (pid %d); stopping the process group.", detail, pid)
				if report != nil {
					report(detail)
				}
				stopProcessGroup(pid, startTime, startErr == nil)
				return
			}
		}
	}()
	return guardrail
}

// agentTreeRSS sums the resident memory of a process and its descendants and
// names the largest one, so the failure says what actually grew.
func agentTreeRSS(pid int) (uint64, string) {
	total := uint64(0)
	largest := uint64(0)
	name := fmt.Sprintf("pid %d", pid)
	for _, current := range append([]int{pid}, terminal.GetTerminalChildPIDs(pid)...) {
		rss, comm, err := terminal.GetProcessRSS(current)
		if err != nil || rss == 0 {
			continue
		}
		total += rss
		if rss > largest {
			largest = rss
			if comm != "" {
				name = comm
			}
		}
	}
	return total, name
}

// stopProcessGroup terminates the agent and every child it spawned. A graceful
// signal comes first so the CLI can flush its own diagnostics, then the group is
// killed if anything survives.
func stopProcessGroup(pid int, expectedStartTime uint64, identityKnown bool) {
	if pid <= 0 {
		return
	}
	// The caller captured this process instance's kernel start time. The delayed SIGKILL
	// below must only fire if the same process still owns this PID: after the
	// graceful SIGTERM the leader is often reaped within 3s, and the kernel can
	// hand the freed PID to an unrelated process. A bare liveness check (kill 0)
	// then succeeds on that stranger and -pid SIGKILLs its whole group, which in
	// the test suite tore down parallel tests (the 8 MB guardrail helper killing
	// runner.test). A different start time means the PID was reused, so we skip.
	if identityKnown {
		if !sameGuardedProcess(pid, expectedStartTime) {
			return
		}
	}
	_ = syscall.Kill(-pid, syscall.SIGTERM)
	go func() {
		time.Sleep(3 * time.Second)
		if identityKnown {
			if !sameGuardedProcess(pid, expectedStartTime) {
				return
			}
		} else if err := syscall.Kill(pid, 0); err != nil && err != syscall.EPERM {
			return
		}
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}()
}

// AgentMemoryGuardrailFailure is the recorded reason for a stopped attempt.
func AgentMemoryGuardrailFailure(detail string) string {
	return fmt.Sprintf("%s (%s); it was stopped so the shared host stays responsive. Saved progress is preserved.", AgentMemoryGuardrailPrefix, detail)
}
