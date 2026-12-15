package runner

import (
	"context"
	"encoding/json"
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

// CommandCode's --output-format json is an NDJSON event stream. Running it as
// text meant one blob at exit, which is why a long attempt showed nothing in the
// task terminal. This locks the two halves of the fix: the flag, and the fact
// that the event stream really is persisted live and rendered readably.
const ndjsonFixture = `#!/bin/sh
echo '{"type":"event","event":{"type":"run_start","sessionId":"s1"}}'
echo '{"type":"event","event":{"type":"turn_start","turnNumber":1}}'
echo '{"type":"event","event":{"type":"text_delta","delta":"Hello"}}'
echo '{"type":"event","event":{"type":"text_delta","delta":" from the harness"}}'
sleep 2
echo '{"type":"result","subtype":"success","durationMs":12,"finalText":"Hello from the harness"}'
`

func TestHarnessMachineStreamIsPersistedLiveAndReadable(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	binDir := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fixture := filepath.Join(binDir, "ndjson-harness")
	if err := os.WriteFile(fixture, []byte(ndjsonFixture), 0o755); err != nil {
		t.Fatal(err)
	}

	var (
		mu   sync.Mutex
		seen []string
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
			seen = append(seen, l.Line)
		}
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	r := NewRunner(&config.Config{RunnerID: "fixture-runner", RunnerServerURL: server.URL}, nil)
	var count int64
	done := make(chan error, 1)
	var resultStdout string
	go func() {
		res, err := r.executeCLIHarness(context.Background(), "attempt_ndjson", fixture,
			nil, t.TempDir(), map[string]string{"HOME": home}, 30*time.Second, &count)
		if err == nil && res != nil {
			resultStdout = res.Stdout
		}
		done <- err
	}()

	// The assistant text must reach the log stream before the process exits.
	deadline := time.After(1500 * time.Millisecond)
	for {
		mu.Lock()
		joined := strings.Join(seen, "\n")
		mu.Unlock()
		if strings.Contains(joined, "Hello from the harness") {
			break
		}
		select {
		case <-deadline:
			t.Fatalf("assistant text was not streamed while the harness was still running: %q", joined)
		case <-time.After(50 * time.Millisecond):
		}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	joined := strings.Join(seen, "\n")
	mu.Unlock()
	if strings.Contains(joined, `{"type":"event"`) {
		t.Fatalf("raw NDJSON must never be persisted as terminal text: %q", joined)
	}
	if !strings.Contains(joined, "turn 1") {
		t.Fatalf("event structure should stay visible: %q", joined)
	}
	if strings.Contains(resultStdout, `{"type":"event"`) {
		t.Fatalf("Stdout must be the readable projection, not raw NDJSON: %q", resultStdout)
	}
	if !strings.Contains(resultStdout, "Hello from the harness") {
		t.Fatalf("Stdout must retain the assistant answer: %q", resultStdout)
	}
}

func TestRenderHarnessStreamLineClassifiesEvents(t *testing.T) {
	cases := []struct {
		name        string
		line        string
		wantText    bool
		wantContain string
	}{
		{"delta", `{"type":"event","event":{"type":"text_delta","delta":"hi"}}`, true, "hi"},
		{"model", `{"type":"event","event":{"type":"model_request_start","model":"deepseek/v4"}}`, false, "model: deepseek/v4"},
		{"turn", `{"type":"event","event":{"type":"turn_start","turnNumber":2}}`, false, "turn 2"},
		{"result suppressed", `{"type":"result","subtype":"success","finalText":"hi"}`, false, ""},
		{"bookkeeping", `{"type":"event","event":{"type":"run_start"}}`, false, ""},
		{"run error", `{"type":"event","event":{"type":"run_error","error":{"name":"TransportError","message":"Reached your 5-hour usage limit. Resets in 23m."}}}`, false, "TransportError: Reached your 5-hour usage limit. Resets in 23m."},
		{"plain", "installing dependencies…", false, "installing dependencies…"},
	}
	for _, c := range cases {
		got, text := renderHarnessStreamLine(c.line)
		if text != c.wantText {
			t.Fatalf("%s: streamedText=%v want %v (%q)", c.name, text, c.wantText, got)
		}
		if c.wantContain != "" && !strings.Contains(got, c.wantContain) {
			t.Fatalf("%s: %q must contain %q", c.name, got, c.wantContain)
		}
		if !c.wantText && c.wantContain == "" && got != "" {
			t.Fatalf("%s: expected no output, got %q", c.name, got)
		}
		if strings.Contains(got, `{"type"`) {
			t.Fatalf("%s: raw JSON leaked: %q", c.name, got)
		}
	}
}

// A non-PTY harness reports a usage limit as a plain non-zero exit with the
// reason buried in the event stream (CommandCode exits 5 with a 429 run_error).
// Classifying that as a generic failure kept the account "verified", so every
// retry relaunched into the same wall and the user saw an unexplained run of
// provider failures. It must surface as a quota limit with its reset window.
const quotaExitFixture = `#!/bin/sh
echo '{"type":"event","event":{"type":"run_start"}}'
echo '{"type":"event","event":{"type":"run_error","error":{"name":"TransportError","message":"POST /v1/generate -> 429 error: Reached your 5-hour usage limit for your plan. Resets in 23m."}}}'
exit 5
`

func TestCLIHarnessClassifiesUsageLimitAsQuota(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	binDir := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fixture := filepath.Join(binDir, "quota-harness")
	if err := os.WriteFile(fixture, []byte(quotaExitFixture), 0o755); err != nil {
		t.Fatal(err)
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	r := NewRunner(&config.Config{RunnerID: "fixture-runner", RunnerServerURL: server.URL}, nil)
	var count int64
	res, err := r.executeCLIHarness(context.Background(), "attempt_quota", fixture,
		nil, t.TempDir(), map[string]string{"HOME": home}, 30*time.Second, &count)
	if err != nil {
		t.Fatal(err)
	}
	if res == nil || res.Status != "QUOTA_LIMITED" {
		t.Fatalf("usage limit must be classified as QUOTA_LIMITED, got %+v", res)
	}
	if res.ExitCode != 75 {
		t.Fatalf("quota exit code = %d, want 75", res.ExitCode)
	}
	if !strings.Contains(res.Error, "Provider quota is limited") {
		t.Fatalf("quota error must name the limit, got %q", res.Error)
	}
	if !strings.Contains(res.Error, "Resets in 23m") {
		t.Fatalf("quota error must carry the reset window, got %q", res.Error)
	}
}
