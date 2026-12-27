package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/terminal"
)

func TestNativeCodexProjectTerminalReattachesAndContinues(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping real Codex CLI PTY test in short mode")
	}
	if _, err := exec.LookPath("codex"); err != nil {
		t.Skip("native Codex CLI is not installed")
	}
	profileHome, workspace := t.TempDir(), t.TempDir()
	if out, err := exec.Command("git", "-C", workspace, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("create a fresh repository: %v %s", err, out)
	}
	requests := make(chan []byte, 8)
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer terminal-fixture-key" {
			http.Error(w, "wrong fixture key", http.StatusUnauthorized)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			http.Error(w, "fixture could not read request", http.StatusBadRequest)
			return
		}
		select {
		case requests <- body:
		default:
			http.Error(w, "fixture request limit", http.StatusTooManyRequests)
			return
		}
		sendCodexFixtureVerdict(w, "CUAN_TERMINAL_ANSWER")
	}))
	defer endpoint.Close()
	if err := agent.EnsureCodexCustomConfig(profileHome, "terminal-fixture-key", endpoint.URL+"/v1", "", 128000); err != nil {
		t.Fatal(err)
	}
	env := []string{
		"CUAN_AGENT_HARNESS=codex",
		"CUAN_AGENT_MODEL=gpt-5",
		"HOME=" + profileHome,
	}
	env = append(env, agent.HarnessCustomEnv(agent.HarnessCodex, "terminal-fixture-key", endpoint.URL+"/v1", "", profileHome, 128000)...)
	terminals := terminal.NewManager(terminal.ManagerConfig{WorkspacesDir: workspace, DefaultShell: "/bin/sh"})
	t.Cleanup(func() { _ = terminals.CloseAll() })

	ctx, cancel := context.WithTimeout(context.Background(), 24*time.Second)
	defer cancel()
	projectID := "fixture-codex-native"
	session, err := terminals.GetOrCreateProjectSession(ctx, projectID, workspace, "", 100, 30, env...)
	if err != nil {
		t.Fatal(err)
	}
	first, _, err := session.Subscribe("browser-first", terminal.ModeInteractive)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Unsubscribe("browser-first")
	waitOutput := func(sub *terminal.Subscriber, marker string) {
		t.Helper()
		var output strings.Builder
		for !strings.Contains(output.String(), marker) {
			select {
			case chunk, ok := <-sub.SendChan:
				if !ok {
					t.Fatalf("Codex terminal ended waiting for %q: %.600q", marker, output.String())
				}
				output.Write(chunk)
			case <-ctx.Done():
				t.Fatalf("Codex terminal did not show %q: %.600q", marker, output.String())
			}
		}
	}
	waitOutput(first, "Ask Codex")
	typeAndObserve := func(client, message string) []byte {
		t.Helper()
		if _, err := session.WriteInput(client, []byte(message+"\r")); err != nil {
			t.Fatal(err)
		}
		encoded, err := json.Marshal(message)
		if err != nil {
			t.Fatal(err)
		}
		expected := string(encoded[1 : len(encoded)-1])
		for {
			select {
			case body := <-requests:
				var request struct {
					Model string
					Input json.RawMessage
				}
				if err := json.Unmarshal(body, &request); err != nil || request.Model != "gpt-5" {
					t.Fatalf("Codex terminal did not use the assigned model: %v", err)
				}
				if strings.Contains(string(request.Input), expected) {
					return request.Input
				}
			case <-ctx.Done():
				history := session.RawHistory()
				t.Fatalf("Codex terminal did not send %q: %.2400q", message, history[max(0, len(history)-2400):])
			}
		}
	}
	const initial = "cuan fixture first terminal turn"
	typeAndObserve("browser-first", initial)
	waitOutput(first, "CUAN_TERMINAL_ANSWER")
	session.Unsubscribe("browser-first")

	resumed, err := terminals.GetOrCreateProjectSession(ctx, projectID, workspace, "", 100, 30, env...)
	if err != nil || resumed != session {
		t.Fatalf("reconnect replaced the active native Codex session: %v", err)
	}
	second, _, err := resumed.Subscribe("browser-next", terminal.ModeInteractive)
	if err != nil {
		t.Fatal(err)
	}
	defer resumed.Unsubscribe("browser-next")
	if err := resumed.ForceRepaint(); err != nil {
		t.Fatal(err)
	}
	waitOutput(second, "Ask Codex")
	input := typeAndObserve("browser-next", "cuan fixture next terminal turn\ncontinue within original scope")
	if !strings.Contains(string(input), initial) {
		t.Fatal("the resumed Codex session lost its first turn")
	}
	waitOutput(second, "CUAN_TERMINAL_ANSWER")
}
