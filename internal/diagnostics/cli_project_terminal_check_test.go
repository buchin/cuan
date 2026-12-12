package diagnostics

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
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
