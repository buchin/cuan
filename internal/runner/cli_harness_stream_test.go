package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/config"
)

// A non-PTY harness prints its work as it goes. cmd.CombinedOutput() buffered
// everything until exit, so a long attempt showed only the runner's pre-flight
// lines: the terminal had nothing live to attach to, keystrokes went nowhere, and
// steering degraded to "agent adapter does not support interactive steering".
// Production reproduced this on attempt att_3f0030a3 — five log lines, nothing
// after "execution_stage started".
//
// This locks the real contract over the real transport: the log endpoint receives
// output while the harness is still running.
func TestCLIHarnessStreamsOutputBeforeExit(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	binDir := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fakeCLI := filepath.Join(binDir, "slowharness")
	// Print, then stay alive long enough that a buffered implementation cannot
	// have exited before the assertion below.
	script := "#!/bin/sh\necho first-line\necho second-line\nsleep 3\necho final-line\n"
	if err := os.WriteFile(fakeCLI, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	var (
		mu       sync.Mutex
		streamed []string
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var payload struct {
			Logs []struct {
				Line string `json:"line"`
			} `json:"logs"`
		}
		_ = json.NewDecoder(req.Body).Decode(&payload)
		mu.Lock()
		for _, l := range payload.Logs {
			streamed = append(streamed, l.Line)
		}
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	r := NewRunner(&config.Config{RunnerID: "fixture-runner", RunnerServerURL: server.URL}, nil)
	// Deliver before the process exits: wait until the first line lands, while
	// the harness still sleeps.
	done := make(chan error, 1)
	var count int64
	go func() {
		res, err := r.executeCLIHarness(context.Background(), "attempt_stream", fakeCLI,
			nil, t.TempDir(), map[string]string{"HOME": home}, 30*time.Second, &count)
		if err == nil && res != nil && !strings.Contains(res.Stdout, "final-line") {
			err = fmt.Errorf("the returned buffer must hold the whole output, got %q", res.Stdout)
		}
		done <- err
	}()

	deadline := time.After(3 * time.Second)
	var observed []string
	for {
		mu.Lock()
		observed = append([]string(nil), streamed...)
		mu.Unlock()
		if strings.Contains(strings.Join(observed, "\n"), "first-line") {
			break
		}
		select {
		case <-deadline:
			t.Fatalf("no output was streamed while the harness was still running: %v", observed)
		case <-time.After(50 * time.Millisecond):
		}
	}

	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if count == 0 {
		t.Fatal("streamed lines must count as progress so the stall watchdog stays quiet")
	}
}

// A failing harness must still expose its exit code and full output.
func TestCLIHarnessReportsFailureWithOutput(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	binDir := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fakeCLI := filepath.Join(binDir, "failingharness")
	if err := os.WriteFile(fakeCLI, []byte("#!/bin/sh\necho partial-work\nexit 7\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	r := NewRunner(&config.Config{RunnerID: "fixture-runner", RunnerServerURL: server.URL}, nil)

	var count int64
	result, err := r.executeCLIHarness(context.Background(), "attempt_fail", fakeCLI,
		nil, t.TempDir(), map[string]string{"HOME": home}, 30*time.Second, &count)
	if err != nil {
		t.Fatalf("executeCLIHarness failed: %v", err)
	}
	if result.Status != "FAILED" || result.ExitCode != 7 {
		t.Fatalf("exit code must survive streaming: %+v", result)
	}
	if !strings.Contains(result.Stdout, "partial-work") {
		t.Fatalf("partial output must be retained: %q", result.Stdout)
	}
}

func TestCLIHarnessStopsHungProcessAsStalled(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	binDir := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fakeCLI := filepath.Join(binDir, "hung-harness")
	script := "#!/bin/sh\necho starting-work\nsleep 30\n"
	if err := os.WriteFile(fakeCLI, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	var (
		mu   sync.Mutex
		logs []string
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var payload struct {
			Logs []struct {
				Stream string `json:"stream"`
				Line   string `json:"line"`
			} `json:"logs"`
		}
		_ = json.NewDecoder(req.Body).Decode(&payload)
		mu.Lock()
		for _, l := range payload.Logs {
			logs = append(logs, l.Stream+":"+l.Line)
		}
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	r := NewRunner(&config.Config{RunnerID: "fixture-runner", RunnerServerURL: server.URL}, nil)

	var count int64
	start := time.Now()
	// The idle window starts when the process is spawned, so it also covers fork,
	// exec and shell startup. At 250ms a loaded machine occasionally killed the
	// fixture before it could print its first line, and the test then failed on
	// the missing output rather than on stall detection. Give startup headroom;
	// the bound below still proves the stall is detected promptly.
	result, err := r.executeCLIHarnessWithIdle(context.Background(), "attempt_hung", fakeCLI,
		nil, t.TempDir(), map[string]string{"HOME": home}, 30*time.Second, 2*time.Second, &count)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("executeCLIHarnessWithIdle failed: %v", err)
	}
	if result == nil || result.Status != "STALLED" {
		t.Fatalf("expected STALLED result for hung CLI harness, got %+v", result)
	}
	if elapsed >= 5*time.Second {
		t.Fatalf("expected hung harness to be stopped promptly, took %s", elapsed)
	}
	if !strings.Contains(result.Stdout, "starting-work") {
		t.Fatalf("expected partial stdout preserved, got %q", result.Stdout)
	}
	mu.Lock()
	joined := strings.Join(logs, "\n")
	mu.Unlock()
	if !strings.Contains(joined, "No new work output") {
		t.Fatalf("expected system stall log line, got:\n%s", joined)
	}
}
