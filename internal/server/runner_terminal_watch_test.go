package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/task"
	"github.com/buchin/cuan/internal/terminal"
	"github.com/gorilla/websocket"
)

func TestRemoteRunnerTerminalWatch(t *testing.T) {
	s, token := setupTestChatServer(t)
	s.cfg.PreferredCodeRunnerID = "instabox"
	s.cfg.PreferredCodeProjectID = "default"
	s.cfg.RunnerToken = "native-runner-test"
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	item, err := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{Title: "Remote workspace", ProjectID: "default"})
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := s.taskSvc.CreateAttempt(ctx, item.ID, "owner", task.CreateAttemptRequest{RunnerID: "instabox", AgentName: "agent_dev"})
	if err != nil {
		t.Fatal(err)
	}

	httpServer := httptest.NewServer(s.Router())
	defer httpServer.Close()
	wsBase := strings.Replace(httpServer.URL, "http", "ws", 1)
	runnerURL := wsBase + "/api/v1/runner/attempts/" + attempt.ID + "/terminal-watch"
	query := url.Values{"task_id": {item.ID}, "runner_id": {"instabox"}}
	runnerHeader := http.Header{"X-Runner-Token": {s.cfg.RunnerToken}}
	dial := websocket.Dialer{HandshakeTimeout: time.Second}
	checkRejected := func(endpoint string, headers http.Header, want int) {
		t.Helper()
		conn, response, err := dial.DialContext(ctx, endpoint, headers)
		if conn != nil {
			conn.Close()
		}
		if response != nil && response.Body != nil {
			response.Body.Close()
		}
		if err == nil || response == nil || response.StatusCode != want {
			t.Fatalf("wanted rejection %d, got %v %v", want, response, err)
		}
	}
	checkRejected(runnerURL+"?"+query.Encode(), http.Header{"Authorization": {"Bearer " + token}}, http.StatusForbidden)
	checkRejected(runnerURL+"?"+query.Encode(), runnerHeader, http.StatusConflict)

	attempt.Status = task.AttemptStatusRunning
	lease := time.Now().Add(time.Minute)
	attempt.LeaseExpiresAt = &lease
	if err := s.taskSvc.Store().UpdateAttempt(ctx, attempt); err != nil {
		t.Fatal(err)
	}
	checkRejected(runnerURL+"?task_id=unrelated&runner_id=instabox", runnerHeader, http.StatusConflict)
	checkRejected(runnerURL+"?task_id="+item.ID+"&runner_id=other", runnerHeader, http.StatusForbidden)

	// No local bridge socket exists for this session. The same native
	// publisher used by the detached runner connects through the outbound API.
	proc, err := terminal.SpawnPTY(ctx, terminal.PTYConfig{
		TaskID: item.ID, WorkDir: t.TempDir(), Shell: "/bin/sh",
		Args:        []string{"-c", "stty -echo; printf 'remote terminal ready\n'; IFS= read -r input; printf 'unexpected input: %s\n' \"$input\""},
		InitialCols: 80, InitialRows: 24,
	})
	if err != nil {
		t.Fatal(err)
	}
	session := terminal.NewSession("runner-sess-"+attempt.ID, item.ID, proc, terminal.ModeInteractive)
	defer session.Close()
	publisherCtx, stop := context.WithCancel(ctx)
	defer stop()
	published := make(chan error, 1)
	go func() {
		published <- terminal.PublishRemoteWatch(publisherCtx, runnerURL+"?"+query.Encode(), runnerHeader, session)
	}()
	for !s.remoteTerminalWatch.Available(attempt.ID) {
		select {
		case err := <-published:
			t.Fatal(err)
		case <-ctx.Done():
			t.Fatal("runner did not register relay")
		case <-time.After(10 * time.Millisecond):
		}
	}
	if terminal.SocketExists(attempt.ID) {
		t.Fatal("fixture unexpectedly registered a local PTY socket")
	}

	apiPath := "/api/v1/tasks/" + item.ID
	req := httptest.NewRequest("GET", apiPath+"/run-agent/history", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	res := httptest.NewRecorder()
	s.Router().ServeHTTP(res, req)
	var payload struct {
		Live struct {
			Attempt  string `json:"attempt_id"`
			ReadOnly bool   `json:"read_only"`
		} `json:"live_session"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &payload); err != nil || payload.Live.Attempt != attempt.ID || !payload.Live.ReadOnly {
		t.Fatalf("missing live watch session: %v %s", err, res.Body.String())
	}
	browserURL := wsBase + apiPath + "/terminal?attach=1&mode=interactive&session_id=runner-sess-"
	checkRejected(browserURL+attempt.ID, nil, http.StatusUnauthorized)
	ownerHeader := http.Header{"Authorization": {"Bearer " + token}}
	checkRejected(browserURL+"att_stale", ownerHeader, http.StatusConflict)
	viewer, _, err := dial.DialContext(ctx, browserURL+attempt.ID, ownerHeader)
	if err != nil {
		t.Fatal(err)
	}
	defer viewer.Close()
	_ = viewer.SetReadDeadline(time.Now().Add(3 * time.Second))
	var message terminal.TerminalMessage
	if err := viewer.ReadJSON(&message); err != nil || message.Session != "runner-sess-"+attempt.ID || message.Mode != "watch" || !message.ReadOnly {
		t.Fatalf("expected watch-only handshake, got %+v %v", message, err)
	}
	kind, data, err := viewer.ReadMessage()
	if err != nil || kind != websocket.BinaryMessage || !strings.Contains(string(data), "remote terminal ready") {
		t.Fatalf("expected native PTY output, got %q %v", data, err)
	}
	for _, frame := range []terminal.TerminalMessage{
		{Type: "mode", Mode: "interactive"},
		{Type: "resize", Cols: 132, Rows: 42},
		{Type: "stdin", Data: "must not reach runner\r"},
	} {
		if err := viewer.WriteJSON(frame); err != nil {
			t.Fatal(err)
		}
	}
	if err := viewer.WriteMessage(websocket.BinaryMessage, []byte("\x00must not reach runner\r")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if cols, rows := proc.GetSize(); cols != 80 || rows != 24 || strings.Contains(string(session.RawHistory()), "unexpected input") {
		t.Fatal("browser changed the remote watch-only session")
	}

	stop()
	_, _, err = viewer.ReadMessage()
	if err == nil {
		t.Fatal("viewer did not disconnect when the runner relay ended")
	}
}
