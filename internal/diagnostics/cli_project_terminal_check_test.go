package diagnostics

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/buchin/cuan/internal/terminal"
)

func TestProjectTerminalCheckReattachesAndVerifiesBrain(t *testing.T) {
	var opens atomic.Int32
	upgrader := websocket.Upgrader{Subprotocols: []string{"cuan-terminal"}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/v1/projects/project/terminal/status":
			if opens.Load() == 0 {
				json.NewEncoder(w).Encode(map[string]any{"session": map[string]any{"active": false}})
				return
			}
			w.Write([]byte(`{"session":{"active":true,"session_id":"fixture-session"},"brain":{"provider":"codex","model_id":"fixture-model"}}`))
		case "/api/v1/projects/project/terminal":
			number := opens.Add(1)
			q := r.URL.Query()
			if number == 2 && (q.Get("session_id") != "fixture-session" || q.Get("attach") != "1" || q.Get("reconnect") != "1") {
				w.WriteHeader(http.StatusConflict)
				return
			}
			conn, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				t.Error(err)
				return
			}
			defer conn.Close()
			conn.WriteJSON(map[string]string{"type": "connected", "session_id": "fixture-session"})
			if number == 1 {
				conn.WriteMessage(websocket.BinaryMessage, []byte("fixture prompt"))
				conn.WriteMessage(websocket.BinaryMessage, []byte(" ready"))
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client := &CuanClient{BaseURL: server.URL, HTTPClient: server.Client(), AuthToken: "fixture-token"}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	report, err := client.checkProjectTerminal(ctx, "project", "prompt ready", false)
	if err != nil || !report.Reattached || !report.ExpectedMatched || report.AlreadyActive || report.Provider != "codex" ||
		report.Model != "fixture-model" || opens.Load() != 2 {
		t.Fatalf("unexpected report %+v, error %v, opens %d", report, err, opens.Load())
	}
}

func TestProjectTerminalCheckSubmitsOnlyToNamedCodexSession(t *testing.T) {
	var opens atomic.Int32
	upgrader := websocket.Upgrader{Subprotocols: []string{"cuan-terminal"}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("workspace") != "isolated" || q.Get("task_id") != "project-term-project--release-proof" {
			t.Errorf("request lost terminal scope: %s", r.URL.RawQuery)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if r.URL.Path == "/api/v1/projects/project/terminal/status" {
			_, _ = w.Write([]byte(`{"session":{"active":true,"session_id":"named-session"},"brain":{"provider":"codex","model_id":"fixture-model"}}`))
			return
		}
		if q.Get("attach") != "1" || q.Get("session_id") != "named-session" {
			t.Error("prompt must attach to the observed session")
			w.WriteHeader(http.StatusConflict)
			return
		}
		call := opens.Add(1)
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		_ = conn.WriteJSON(map[string]string{"type": "connected", "session_id": "named-session"})
		if call != 1 {
			return
		}
		_ = conn.SetReadDeadline(time.Now().Add(time.Second))
		var input terminal.TerminalMessage
		if err := conn.ReadJSON(&input); err != nil || input.Type != "stdin" || !strings.HasPrefix(input.Data, "Verify fixture") || !strings.Contains(input.Data, "CUANINPUT-") {
			t.Errorf("terminal prompt %+v: %v", input, err)
			return
		}
		rendered := strings.Replace(input.Data, "CUANINPUT-", "CUANINPUT-\r\n", 1)
		_ = conn.WriteMessage(websocket.BinaryMessage, []byte(rendered))
		if err := conn.ReadJSON(&input); err != nil || input.Type != "stdin" || input.Data != "\x1b[13u" {
			t.Errorf("terminal submit %+v: %v", input, err)
			return
		}
		_ = conn.WriteMessage(websocket.BinaryMessage, []byte("\x1b[32mVerified\x1b[0m READY_931"))
	}))
	defer server.Close()
	client := &CuanClient{BaseURL: server.URL, HTTPClient: server.Client(), AuthToken: "fixture-token"}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	result, err := client.checkProjectTerminalWithOptions(ctx, "project", projectTerminalCheckOptions{
		Name: "release-proof", Expected: "READY_931", Prompt: "Verify fixture",
	})
	if err != nil || result.Receipt != "Verified" || !result.Reattached || opens.Load() != 2 {
		t.Fatalf("scoped prompt receipt: %+v %v", result, err)
	}
}
