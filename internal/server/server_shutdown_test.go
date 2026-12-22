package server

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
)

func TestGracefulShutdownDrainsRoomEventStream(t *testing.T) {
	s := newTestServerWithMemoryDB(t)
	token := authenticateTestOwner(t, s)
	room := &db.ProjectRoom{ProjectID: "proj-" + db.GenerateUUID()[:8], Title: "Shutdown stream", Topic: "Reconnect after release"}
	if err := s.ProjectStudioRepository().CreateRoom(context.Background(), room); err != nil {
		t.Fatalf("create room: %v", err)
	}

	ts := httptest.NewServer(s.Router())
	defer ts.Close()
	req, err := http.NewRequest(http.MethodGet, fmt.Sprintf("%s/api/rooms/%s/events", ts.URL, room.ID), nil)
	if err != nil {
		t.Fatalf("create stream request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("connect room event stream: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("room event stream status = %d, want 200", resp.StatusCode)
	}

	reader := bufio.NewReader(resp.Body)
	for {
		line, readErr := reader.ReadString('\n')
		if readErr != nil {
			t.Fatalf("read stream handshake: %v", readErr)
		}
		if line == "\n" {
			break
		}
	}

	s.PrepareGracefulShutdown(0)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := ts.Config.Shutdown(ctx); err != nil {
		t.Fatalf("server shutdown waited on a resumable event stream: %v", err)
	}
	if _, err := reader.ReadString('\n'); err != io.EOF {
		t.Fatalf("stream should close cleanly after shutdown, got %v", err)
	}
}
