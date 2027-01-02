package runner

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/task"
	"github.com/buchin/cuan/internal/terminal"
)

func TestAgentGuardrailRejectsReusedProcessID(t *testing.T) {
	startTime, err := terminal.GetProcessStartTime(os.Getpid())
	if err != nil {
		t.Skipf("process identity is unavailable: %v", err)
	}
	if !sameGuardedProcess(os.Getpid(), startTime) {
		t.Fatal("current process identity did not match its captured start time")
	}
	if sameGuardedProcess(os.Getpid(), startTime+1) {
		t.Fatal("guardrail accepted a PID with a different process start time")
	}
}

func TestAgentMaxRSSMB(t *testing.T) {
	t.Setenv("CUAN_AGENT_MAX_RSS_MB", "")
	if got := AgentMaxRSSMB(); got != DefaultAgentMaxRSSMB {
		t.Fatalf("default = %d, want %d", got, DefaultAgentMaxRSSMB)
	}
	t.Setenv("CUAN_AGENT_MAX_RSS_MB", "2048")
	if got := AgentMaxRSSMB(); got != 2048 {
		t.Fatalf("override = %d, want 2048", got)
	}
	t.Setenv("CUAN_AGENT_MAX_RSS_MB", "not-a-number")
	if got := AgentMaxRSSMB(); got != DefaultAgentMaxRSSMB {
		t.Fatalf("invalid fell through to %d", got)
	}
	t.Setenv("CUAN_AGENT_MAX_RSS_MB", "0")
	if got := AgentMaxRSSMB(); got != 0 {
		t.Fatalf("disabled = %d, want 0", got)
	}
}

func TestAgentNice(t *testing.T) {
	t.Setenv("CUAN_AGENT_NICE", "")
	if got := AgentNice(); got != DefaultAgentNice {
		t.Fatalf("default = %d, want %d", got, DefaultAgentNice)
	}
	t.Setenv("CUAN_AGENT_NICE", "0")
	if got := AgentNice(); got != 0 {
		t.Fatalf("disabled = %d, want 0", got)
	}
	LowerAgentPriority(0)
}

// The helper process allocates enough memory that a small limit must stop it.
func TestAgentGuardrailHelperProcess(t *testing.T) {
	if os.Getenv("CUAN_GUARDRAIL_HELPER") != "1" {
		return
	}
	ballast := make([]byte, 64<<20)
	for i := range ballast {
		ballast[i] = byte(i)
	}
	time.Sleep(30 * time.Second)
	os.Exit(0)
}

func guardrailHelperProcess(t *testing.T) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=TestAgentGuardrailHelperProcess")
	cmd.Env = append(os.Environ(), "CUAN_GUARDRAIL_HELPER=1")
	// The guardrail kills the helper's whole process group. A new session keeps
	// that group unambiguously private: with only Setpgid the helper could share
	// the test binary's group on Linux, and the guardrail's kill then tore down
	// the parent test process's subprocess plumbing. Tests that ran afterwards
	// saw empty child output and failed on hosts where this ran first.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	return cmd
}

func TestAgentMemoryGuardrailStopsRunawayProcess(t *testing.T) {
	previous := agentGuardrailInterval
	agentGuardrailInterval = 100 * time.Millisecond
	t.Cleanup(func() { agentGuardrailInterval = previous })

	cmd := guardrailHelperProcess(t)
	// Bound the guardrail's sampler to this test. With an uncancelled
	// context.Background() the goroutine keeps sampling after the helper exits;
	// once the kernel reuses that PID the next sample can trip on an unrelated
	// process and stopProcessGroup it, tearing down sibling tests that run in
	// parallel (observed as TestInteractivePTYAcceptsTypedInput failing under the
	// full suite). Cancelling on cleanup removes the dangling sampler.
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	var reported string
	guardrail := StartAgentMemoryGuardrail(ctx, cmd.Process.Pid, 8, func(detail string) {
		reported = detail
	})
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if _, tripped := guardrail.Tripped(); tripped {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	detail, tripped := guardrail.Tripped()
	if !tripped {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		_ = cmd.Wait()
		t.Fatal("a process above the limit was not stopped")
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	select {
	case <-exited:
	case <-time.After(10 * time.Second):
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		t.Fatal("the guardrail did not terminate the process")
	}
	if reported == "" || reported != detail || !strings.Contains(detail, "MB") {
		t.Fatalf("guardrail detail not reported: %q / %q", reported, detail)
	}
}

func TestAgentMemoryGuardrailDisabledByZeroLimit(t *testing.T) {
	previous := agentGuardrailInterval
	agentGuardrailInterval = 50 * time.Millisecond
	t.Cleanup(func() { agentGuardrailInterval = previous })

	cmd := guardrailHelperProcess(t)
	defer func() {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		_ = cmd.Wait()
	}()
	guardrail := StartAgentMemoryGuardrail(context.Background(), cmd.Process.Pid, 0, func(string) {
		t.Error("disabled guardrail reported a breach")
	})
	time.Sleep(300 * time.Millisecond)
	if _, tripped := guardrail.Tripped(); tripped {
		t.Fatal("a disabled guardrail tripped")
	}
}

func TestAgentMemoryGuardrailFailureIsNotInfraFault(t *testing.T) {
	failure := AgentMemoryGuardrailFailure("node used 5120 MB, above the 4096 MB limit")
	if !strings.HasPrefix(failure, AgentMemoryGuardrailPrefix) {
		t.Fatalf("failure text does not carry the marker: %q", failure)
	}
	if IsInfraFault(task.AttemptStatusFailed, failure, 143) {
		t.Fatal("a guardrail stop was classified as a platform interruption")
	}
	if !IsInfraFault(task.AttemptStatusFailed, "exit code 143", 143) {
		t.Fatal("an unrelated signal exit stopped being an infra fault")
	}
}
