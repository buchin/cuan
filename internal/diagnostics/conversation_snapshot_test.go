package diagnostics

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestConversationSnapshotPreservesRecoveryState(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-token" {
			t.Error("missing authorization")
		}
		w.Write([]byte(`{"messages":[],"task_count":0,"requests":[{"request_id":"fixture","state":"queued","safe_error":"Waiting for available AI capacity.","recovery_action":"check_usage"}]}`))
	}))
	defer server.Close()
	c := &CuanClient{BaseURL: server.URL, AuthToken: "fixture-token", HTTPClient: server.Client()}
	previous := globalCuanClient
	globalCuanClient = c
	t.Cleanup(func() { globalCuanClient = previous })
	snapshot, err := c.GetConversationSnapshot(context.Background(), "room", 10)
	if err != nil {
		t.Fatal(err)
	}
	requests := snapshot["requests"].([]map[string]any)
	if len(requests) != 1 || requests[0]["recovery_action"] != "check_usage" {
		t.Fatal("recovery information lost", snapshot)
	}
	var out, errors bytes.Buffer
	if status := RunChatCLI([]string{"messages", "room"}, &out, &errors); status != 0 || !strings.Contains(out.String(), "queued") || !strings.Contains(out.String(), "Waiting for available AI capacity") {
		t.Fatal(status, out.String(), errors.String())
	}
}

func TestConversationSnapshotBoundsLinkedTasksAndRequestTraces(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("limit"); got != "50" {
			t.Errorf("message limit = %q, want bounded limit 50", got)
		}
		tasks := make([]map[string]any, 0, 20)
		requests := make([]map[string]any, 0, 20)
		for i := 0; i < 20; i++ {
			status := "done"
			if i == 19 {
				status = "review"
			}
			tasks = append(tasks, map[string]any{
				"id": fmt.Sprintf("task-%02d", i), "title": fmt.Sprintf("Task %02d", i), "status": status,
				"summary": "Short status", "complete_note": strings.Repeat("detail ", 500),
				"instructions": strings.Repeat("scope ", 1000), "dod_checklist": []any{"full acceptance details"},
			})
			steps := make([]map[string]any, 0, 10)
			for j := 0; j < 10; j++ {
				steps = append(steps, map[string]any{"seq": j + 1, "kind": "analysis", "text": strings.Repeat("trace ", 200)})
			}
			requests = append(requests, map[string]any{
				"request_id": fmt.Sprintf("request-%02d", i), "state": "completed",
				"owner_id": "owner-private", "steps": steps,
			})
		}
		body, _ := json.Marshal(map[string]any{"tasks": tasks, "requests": requests, "messages": []any{}})
		_, _ = w.Write(body)
	}))
	defer server.Close()
	c := &CuanClient{BaseURL: server.URL, AuthToken: "fixture-token", HTTPClient: server.Client()}

	snapshot, err := c.GetConversationSnapshot(context.Background(), "room", 100)
	if err != nil {
		t.Fatal(err)
	}
	tasks := snapshot["tasks"].([]map[string]any)
	if len(tasks) != conversationTaskSummaryLimit || snapshot["tasks_has_more"] != true {
		t.Fatalf("task summaries were not bounded: len=%d more=%v", len(tasks), snapshot["tasks_has_more"])
	}
	if tasks[0]["id"] != "task-19" || tasks[0]["status"] != "review" {
		t.Fatalf("active task was not prioritized in compact summaries: %+v", tasks[0])
	}
	if _, ok := tasks[0]["instructions"]; ok {
		t.Fatal("full task instructions leaked into the compact conversation snapshot")
	}
	if len(tasks[0]["complete_note"].(string)) > 1830 {
		t.Fatal("active task outcome note was not bounded")
	}

	requests := snapshot["requests"].([]map[string]any)
	if len(requests) != conversationRequestSummaryLimit || snapshot["requests_has_more"] != true {
		t.Fatalf("request summaries were not bounded: len=%d more=%v", len(requests), snapshot["requests_has_more"])
	}
	if requests[len(requests)-1]["request_id"] != "request-19" {
		t.Fatalf("newest request missing from compact summary: %+v", requests[len(requests)-1])
	}
	if _, ok := requests[len(requests)-1]["owner_id"]; ok {
		t.Fatal("owner identifiers should not be repeated in the compact request summary")
	}
	steps := requests[len(requests)-1]["steps"].([]map[string]any)
	if len(steps) != 6 || len(steps[0]["text"].(string)) > 470 {
		t.Fatalf("request trace was not bounded: steps=%d text length=%d", len(steps), len(steps[0]["text"].(string)))
	}
}
