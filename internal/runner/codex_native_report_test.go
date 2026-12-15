package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/config"
	"github.com/buchin/cuan/internal/task"
)

func TestNativeCodexReportsThroughBoundRunnerMCP(t *testing.T) {
	if _, err := exec.LookPath("codex"); err != nil {
		t.Skip("native Codex CLI is not installed")
	}
	profile, workspace := t.TempDir(), t.TempDir()
	if out, err := exec.Command("git", "-C", workspace, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("create a fresh repository: %v %s", err, out)
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "cuan"), []byte("#!/bin/sh\nexit 33\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	var reports atomic.Int32
	var calls atomic.Int32
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/report" {
			fmt.Fprint(w, "{}")
			return
		}
		if r.Header.Get("Authorization") != "Bearer approved-attempt-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Method == http.MethodPost {
			var report struct {
				State   string `json:"state"`
				Summary string `json:"summary"`
			}
			if err := json.NewDecoder(r.Body).Decode(&report); err != nil || report.State != "review" || report.Summary != "Verified fixture work" {
				http.Error(w, "Unexpected report", http.StatusBadRequest)
				return
			}
			reports.Add(1)
			fmt.Fprint(w, `{"status":"review"}`)
			return
		}
		if reports.Load() > 0 {
			fmt.Fprint(w, `{"summary":"Verified fixture work","complete_note":"Observed original work","activities":[{"attempt_id":"codex-native-report","activity_type":"agent_report","new_status":"review"}]}`)
		} else {
			fmt.Fprint(w, "{}")
		}
	}))
	defer api.Close()
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" {
			http.NotFound(w, r)
			return
		}
		var request struct {
			Input     json.RawMessage
			Reasoning struct{ Effort string }
			Tools     []struct {
				Name  string
				Tools []struct{ Name string }
			}
		}
		if r.Header.Get("Authorization") != "Bearer fixture-only-key" || json.NewDecoder(r.Body).Decode(&request) != nil {
			http.Error(w, "Wrong account", http.StatusUnauthorized)
			return
		}
		if request.Reasoning.Effort != "high" {
			t.Errorf("Codex task effort = %q, want high", request.Reasoning.Effort)
		}
		var reportTool, namespace string
		for _, tool := range request.Tools {
			if strings.HasSuffix(tool.Name, "__report_current_task") {
				reportTool = tool.Name
			}
			for _, function := range tool.Tools {
				if strings.HasPrefix(tool.Name, "mcp__cuan") && function.Name == "report_current_task" {
					reportTool, namespace = function.Name, tool.Name
				}
			}
		}
		if reportTool == "" || !strings.Contains(string(request.Input), "Approved reporting fixture") {
			t.Logf("Codex request tools: %+v; authorized prompt present=%t", request.Tools, strings.Contains(string(request.Input), "Approved reporting fixture"))
			http.Error(w, "Missing approved tool or request", http.StatusBadRequest)
			return
		}
		if strings.Contains(string(request.Input), "fixture-report-call") {
			item := map[string]any{"id": "msg_report", "type": "message", "role": "assistant", "status": "completed",
				"content": []map[string]any{{"type": "output_text", "text": "Report saved.", "annotations": []string{}}}}
			sendNativeCodexReportFixture(w, "resp_finished", item)
			return
		}
		calls.Add(1)
		item := map[string]any{"id": "fc_report", "type": "function_call", "call_id": "fixture-report-call", "name": reportTool, "status": "completed",
			"arguments": `{"state":"review","summary":"Verified fixture work","complete_note":"Observed original work"}`}
		if namespace != "" {
			item["namespace"] = namespace
		}
		sendNativeCodexReportFixture(w, "resp_report", item)
	}))
	defer model.Close()

	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	runner := NewRunner(&config.Config{RunnerID: "native-codex-test", RunnerServerURL: api.URL}, nil)
	taskRecord := &task.Task{ID: "codex-native-task", Title: "Approved reporting fixture"}
	attempt := &task.TaskAttempt{ID: "codex-native-report"}
	capability := &TaskAgentCapability{API: api.URL + "/report", Token: "approved-attempt-token", TaskID: taskRecord.ID, AttemptID: attempt.ID}
	capabilityJSON, err := json.Marshal(capability)
	if err != nil {
		t.Fatal(err)
	}
	harness, ok := interactiveHarnessForBrain(&agent.ProviderAccount{Provider: agent.HarnessCodex, AuthMode: "subscription", ModelID: "gpt-5", ReasoningEffort: "high"}, "", workspace)
	if !ok {
		t.Fatal("Codex installed without a task PTY")
	}
	codexHome, err := agent.PrepareCodexHome(profile)
	if err != nil {
		t.Fatal(err)
	}
	harness.Args = append(harness.Args, agent.CodexResponsesArgs(model.URL+"/v1")...)
	env := map[string]string{
		"HOME": profile, "CODEX_HOME": codexHome, "OPENAI_API_KEY": "fixture-only-key",
		"CUAN_TASK_EXECUTABLE": executable, "CUAN_TASK_CAPABILITY_JSON": string(capabilityJSON),
	}
	claim := ClaimTaskResponse{Task: taskRecord, Attempt: attempt, TaskAgent: capability}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var count int64
	result, err := runner.executeHarnessInPTY(ctx, claim, taskRecord, attempt, "Approved reporting fixture", workspace, env, 20*time.Second, &count, harness)
	if err != nil || result == nil || result.Status != "SUCCESS" || reports.Load() != 1 || calls.Load() != 1 {
		if logs, err := os.ReadFile(filepath.Join(codexHome, "log", "codex-tui.log")); err == nil {
			for _, line := range strings.Split(string(logs), "\n") {
				if strings.Contains(strings.ToLower(line), "mcp") {
					t.Log(line)
				}
			}
		}
		t.Fatalf("native Codex did not submit exactly one bound report: reports=%d calls=%d result=%+v err=%v", reports.Load(), calls.Load(), result, err)
	}
}

func sendNativeCodexReportFixture(w http.ResponseWriter, id string, item map[string]any) {
	w.Header().Set("Content-Type", "text/event-stream")
	response := map[string]any{"id": id, "model": "gpt-5", "status": "completed", "output": []any{item}}
	added := make(map[string]any, len(item))
	for k, v := range item {
		added[k] = v
	}
	added["status"] = "in_progress"
	if item["type"] == "function_call" {
		added["arguments"] = ""
	}
	for _, event := range []map[string]any{
		{"type": "response.created", "response": map[string]any{"id": id, "model": "gpt-5", "status": "in_progress", "output": []any{}}},
		{"type": "response.output_item.added", "output_index": 0, "item": added},
		{"type": "response.output_item.done", "output_index": 0, "item": item},
		{"type": "response.completed", "response": response},
	} {
		data, _ := json.Marshal(event)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event["type"], data)
	}
}
