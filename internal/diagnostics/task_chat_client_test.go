package diagnostics

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/taskcli"
)

func TestBoundTaskSessionChatUsesTaskCapabilityAndEnforcesIsolation(t *testing.T) {
	ownerRoomID := "00000000-0000-4000-8000-000000000001"
	isoRoomID := "11111111-2222-4333-8444-555555555555"

	var createdPayload map[string]string
	var sentPayload map[string]string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer task-secret-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/task-agent/task-123/chat/conversations":
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &createdPayload)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":                 "topic_" + isoRoomID,
				"conversation_id":    isoRoomID,
				"agent_id":           "agent_cuan",
				"agent_name":         "@cuan",
				"name":               "QA Isolated Room",
				"actor_type":         "task_session",
				"actor_handle":       "@qa",
				"created_by_task_id": "task-123",
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/task-agent/task-123/chat/conversations/"+isoRoomID+"/messages":
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &sentPayload)
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status":         "queued",
				"room_id":        isoRoomID,
				"actor_type":     "task_session",
				"actor_handle":   "@qa",
				"source_task_id": "task-123",
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/task-agent/task-123/chat/conversations":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"contacts": []map[string]any{
					{
						"conversation_id":    isoRoomID,
						"name":               "QA Isolated Room",
						"agent_id":           "agent_cuan",
						"actor_type":         "task_session",
						"actor_handle":       "@qa",
						"created_by_task_id": "task-123",
					},
				},
				"total": 1,
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/task-agent/task-123/chat/conversations/"+isoRoomID+"/messages":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"messages": []map[string]any{
					{
						"author_type":    "user",
						"author_name":    "@qa",
						"actor_type":     "task_session",
						"actor_handle":   "@qa",
						"source_task_id": "task-123",
						"content":        "Hello @cuan",
					},
				},
			})
		case strings.Contains(r.URL.Path, ownerRoomID):
			http.Error(w, `{"error":"bound task sessions can only access isolated test rooms they created; access to Owner rooms is denied"}`, http.StatusForbidden)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	capJSON, _ := json.Marshal(taskcli.Capability{
		API:       srv.URL + "/api/v1/task-agent/task-123",
		Token:     "task-secret-token",
		TaskID:    "task-123",
		AttemptID: "att-123",
	})
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", "")
	t.Setenv("CUAN_TASK_CAPABILITY_JSON", string(capJSON))

	// 1. cuan chat new succeeds without "bound task sessions cannot act as Owner"
	var out, errs bytes.Buffer
	if code := RunChatCLI([]string{"new", "--title", "QA Isolated Room"}, &out, &errs); code != 0 {
		t.Fatalf("cuan chat new failed (code %d): %s", code, errs.String())
	}
	if !strings.Contains(out.String(), isoRoomID) {
		t.Fatalf("expected room ID in output, got: %s", out.String())
	}
	if createdPayload["title"] != "QA Isolated Room" {
		t.Fatalf("unexpected create payload: %+v", createdPayload)
	}

	// 2. cuan chat send succeeds on isolated room
	out.Reset()
	errs.Reset()
	if code := RunChatCLI([]string{"send", isoRoomID, "Hello @cuan", "--wait=false"}, &out, &errs); code != 0 {
		t.Fatalf("cuan chat send failed (code %d): %s", code, errs.String())
	}
	if sentPayload["message"] != "Hello @cuan" {
		t.Fatalf("unexpected send payload: %+v", sentPayload)
	}

	// 3. cuan chat list and messages succeed on isolated room
	out.Reset()
	errs.Reset()
	if code := RunChatCLI([]string{"list"}, &out, &errs); code != 0 {
		t.Fatalf("cuan chat list failed (code %d): %s", code, errs.String())
	}
	if !strings.Contains(out.String(), isoRoomID) {
		t.Fatalf("expected isolated room in list output, got: %s", out.String())
	}

	out.Reset()
	errs.Reset()
	if code := RunChatCLI([]string{"messages", isoRoomID}, &out, &errs); code != 0 {
		t.Fatalf("cuan chat messages failed (code %d): %s", code, errs.String())
	}
	if !strings.Contains(out.String(), "@qa") {
		t.Fatalf("expected @qa actor in messages output, got: %s", out.String())
	}

	// 4. Accessing Owner room is rejected
	out.Reset()
	errs.Reset()
	if code := RunChatCLI([]string{"send", ownerRoomID, "intrusion", "--wait=false"}, &out, &errs); code == 0 {
		t.Fatalf("expected failure sending to Owner room, got code 0")
	}
	if !strings.Contains(errs.String(), "403") {
		t.Fatalf("expected 403 error sending to Owner room, got: %s", errs.String())
	}

	out.Reset()
	errs.Reset()
	if code := RunChatCLI([]string{"messages", ownerRoomID}, &out, &errs); code == 0 {
		t.Fatalf("expected failure reading Owner room, got code 0")
	}
	if !strings.Contains(errs.String(), "403") {
		t.Fatalf("expected 403 error reading Owner room, got: %s", errs.String())
	}

	// 5. Non-chat Owner write operations remain blocked
	if err := taskSessionOwnerWriteError(); err == nil || !strings.Contains(err.Error(), "bound task sessions cannot act as Owner") {
		t.Fatalf("expected taskSessionOwnerWriteError to remain active, got: %v", err)
	}
}
