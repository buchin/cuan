package inboxruntime

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/server/inboxtool"
)

func TestInboxRuntimeStreamObservedEventsAndRedaction(t *testing.T) {
	var trace []string
	s := &Stream{Step: func(k, v string) { trace = append(trace, k+":"+v) }}
	lines := []string{
		`{"event":"init","conversation_id":"11111111-2222-3333-4444-555555555555","init":{"cwd":"private-token"}}`,
		`{"event":"step_update","step_update":{"step_index":1,"state":"ACTIVE","step_type":"agent_response","text_delta":"private-reasoning"}}`,
		`{"event":"step_update","step_update":{"step_index":2,"state":"ACTIVE","step_type":"tool","tool_name":"view_file","tool_info":{"parameters":{"AbsolutePath":"private-token"}}}}`,
		`{"event":"step_update","step_update":{"step_index":2,"state":"ERROR","step_type":"tool","tool_name":"view_file","duration_seconds":0.2,"tool_info":{"error":"private-error"}}}`,
		`{"event":"step_update","step_update":{"step_index":2,"state":"ERROR","step_type":"tool","tool_name":"view_file","duration_seconds":0.2}}`,
		`{"event":"step_update","step_update":{"step_index":3,"state":"DONE","step_type":"tool","tool_name":"private-name","tool_info":{"output":"private-output"}}}`,
		`{"event":"step_update","step_update":{"step_index":4,"state":"DONE","step_type":"agent_response","text_delta":"private-reasoning","duration_seconds":1.4}}`,
		`{"event":"result","result":{"status":"SUCCESS","response":"Jawaban ✓"}}`,
	}
	raw := strings.Join(lines, "\r\n")
	for i := 0; i < len(raw); i += 7 {
		end := i + 7
		if end > len(raw) {
			end = len(raw)
		}
		if n, err := s.Write([]byte(raw[i:end])); err != nil || n != end-i {
			t.Fatal(n, err)
		}
	}
	final, failure, _ := s.Finish()
	var res struct {
		Status   string `json:"status"`
		Response string `json:"response"`
	}
	if err := json.Unmarshal([]byte(final), &res); failure != "" || err != nil || res.Status != "SUCCESS" || res.Response != "Jawaban ✓" || s.ToolFailures != 1 {
		t.Fatal("runtime result", failure, err, res, s.ToolFailures)
	}
	joined := strings.Join(trace, "\n")
	if strings.Contains(joined, "private") || !strings.Contains(joined, "runtime_tool_failed:Tool #2 · Read file failed (0.2 s).") || !strings.Contains(joined, "runtime_tool_finished:Tool #3 · Tool activity ended.") {
		t.Fatal("unsafe or inaccurate trace", trace)
	}
	if strings.Count(joined, "runtime_tool_failed:") != 1 {
		t.Fatal("duplicate tool event")
	}
	if s.ToolDetailEvents != 3 || s.ToolInputEvents != 1 || s.ToolOutputEvents != 1 || s.ToolErrorEvents != 1 {
		t.Fatal("missing or duplicated native detail presence", s.ToolDetailEvents, s.ToolInputEvents, s.ToolOutputEvents, s.ToolErrorEvents)
	}
}

func TestInboxRuntimeCountersSurviveTimelineLimit(t *testing.T) {
	s := &Stream{Step: func(string, string) {}}
	for i := 0; i < 80; i++ {
		s.Write([]byte(fmt.Sprintf(`{"event":"step_update","step_update":{"step_index":%d,"state":"ERROR","step_type":"tool","tool_name":"read_file","tool_info":{"error":"PRIVATE_ERROR","parameters":{"path":"PRIVATE_PATH"},"output":"PRIVATE_CONTENT"}}}`+"\n", i)))
	}
	s.Finish()
	if !s.Truncated || s.ToolCalls != 80 || s.ToolFailures != 80 || s.ToolInputEvents != 80 || s.ToolOutputEvents != 80 || s.ToolErrorEvents != 80 {
		t.Fatal("timeline limit lost aggregate evidence")
	}
}
func TestInboxRuntimeStreamRejectsIncompleteAndMalformed(t *testing.T) {
	for _, c := range []struct{ raw, want string }{
		{`{"event":"init"}`, "runtime_missing_result"},
		{"private-text\n", "runtime_invalid"},
		{"{\"event\":\"result\",\"result\":{\"status\":\"SUCCESS\",\"response\":\"ok\"}}\n{\"event\":\"init\"}", "runtime_invalid"},
		{`{"event":"result","result":null}`, "runtime_invalid"},
	} {
		s := &Stream{}
		s.Write([]byte(c.raw))
		out, failure, reason := s.Finish()
		if out != "" || failure == "" || reason != c.want || strings.Contains(failure, "private") {
			t.Fatal("bad protocol accepted", reason, failure)
		}
	}
	s := &Stream{}
	s.Write([]byte(strings.Repeat("x", LineLimit+1)))
	s.Write([]byte("more private"))
	if len(s.pending) != 0 {
		t.Fatal("unbounded buffer")
	}
	_, _, reason := s.Finish()
	if reason != "runtime_overflow" {
		t.Fatal(reason)
	}
}
func TestInboxRuntimeStreamTraceCapKeepsFinalResult(t *testing.T) {
	count := 0
	s := &Stream{Step: func(k, v string) { count++ }}
	for i := 0; i < 100; i++ {
		s.Write([]byte(fmt.Sprintf("{\"event\":\"step_update\",\"step_update\":{\"step_index\":%d,\"state\":\"DONE\",\"step_type\":\"tool\",\"tool_name\":\"view_file\"}}\n", i)))
	}
	final, _ := json.Marshal(map[string]any{"event": "result", "result": map[string]string{"status": "SUCCESS", "response": "ok"}})
	s.Write(final)
	out, failure, _ := s.Finish()
	if failure != "" || out == "" || count != 65 || !s.Truncated {
		t.Fatal("trace cap discarded result", count, failure)
	}
}

func TestInboxRuntimeDeniedActionsAreSafeAndNotSuccessEvidence(t *testing.T) {
	var trace []string
	s := &Stream{Step: func(k, v string) { trace = append(trace, k+":"+v) }}
	s.Write([]byte(`{"event":"result","result":{"status":"SUCCESS","response":"","denied_actions":[{"action":"private-command","display_name":"private-path"}]}}`))
	raw, failure, _ := s.Finish()
	if failure != "" {
		t.Fatal(failure)
	}
	var res struct {
		Status        string            `json:"status"`
		Response      string            `json:"response"`
		DeniedActions []json.RawMessage `json:"denied_actions"`
	}
	if err := json.Unmarshal([]byte(raw), &res); err != nil || len(res.DeniedActions) != 1 || res.Response != "" {
		t.Fatal("expected denied_actions preserved", raw, err)
	}
	joined := strings.Join(trace, "\n")
	if !strings.Contains(joined, "runtime_permission_denied") || strings.Contains(joined, "private") {
		t.Fatal("unsafe or missing denial", joined)
	}
}

func TestNativeQuotaErrorMessageIsNotToolActivity(t *testing.T) {
	var labels []string
	stream := &Stream{Step: func(kind, text string) { labels = append(labels, kind+text) }}
	stream.Write([]byte(`{"event":"init","conversation_id":"3dd79168-31b5-4bf1-bfb0-2cad9751306c"}
{"event":"step_update","step_update":{"step_index":0,"state":"DONE","step_type":"user_input"}}
{"event":"step_update","step_update":{"step_index":1,"state":"DONE","step_type":"error_message","text":"PRIVATE_PROVIDER_ERROR"}}
{"event":"result","result":{"status":"ERROR","message":"RESOURCE_EXHAUSTED"}}
`))
	raw, failure, _ := stream.Finish()
	if failure != "" || raw == "" || stream.UnsafeTool || stream.Invalid || stream.Overflow {
		t.Fatal("native error lifecycle blocked safe fallback", failure, stream.UnsafeTool)
	}
	if strings.Contains(strings.Join(labels, " "), "PRIVATE_PROVIDER_ERROR") {
		t.Fatal("provider diagnostic leaked")
	}
	stream = &Stream{}
	stream.Write([]byte(`{"event":"step_update","step_update":{"step_type":"error_message","tool_name":"run_command"}}
`))
	stream.Finish()
	if !stream.UnsafeTool {
		t.Fatal("tool-bearing error allowed replay")
	}
}

// Native Gemini transcripts use read_file; preserve safe read-only failover
// without broadening replay permission to arbitrary tool aliases.
func TestNativeReadFileQuotaActivity(t *testing.T) {
	for _, name := range []string{"read_file", "view_file", "write_file", "run_command", "unrecognized_tool", ""} {
		t.Run(name, func(t *testing.T) {
			var labels []string
			stream := &Stream{Step: func(k, v string) { labels = append(labels, k+":"+v) }}
			for _, state := range []string{"ACTIVE", "DONE", "ERROR"} {
				row := map[string]any{"event": "step_update", "step_update": map[string]any{"step_index": 2, "state": state, "step_type": "tool", "tool_name": name, "tool_info": map[string]any{"output": "PRIVATE_FILE_CONTENT"}}}
				b, _ := json.Marshal(row)
				stream.Write(append(b, '\n'))
			}
			stream.Write([]byte(`{"event":"result","result":{"status":"ERROR","message":"RESOURCE_EXHAUSTED"}}`))
			_, failure, _ := stream.Finish()
			safe := name == "read_file" || name == "view_file"
			if failure != "" || stream.UnsafeTool == safe {
				t.Fatal("wrong replay classification", name, stream.UnsafeTool, failure)
			}
			trace := strings.Join(labels, "\n")
			if strings.Contains(trace, "PRIVATE") {
				t.Fatal("file output leaked")
			}
			if safe && !strings.Contains(trace, "Read file failed") {
				t.Fatal("read label missing", trace)
			}
		})
	}
}

func TestInboxRuntimeStreamToolBudgetExceeded(t *testing.T) {
	cancelled := false
	var traces []string
	stream := &Stream{
		MaxToolCalls: 3,
		Cancel:       func() { cancelled = true },
		Step:         func(k, v string) { traces = append(traces, k+":"+v) },
	}
	// Tool 1
	stream.Write([]byte(`{"event":"step_update","step_update":{"step_index":1,"state":"ACTIVE","step_type":"tool","tool_name":"read_file"}}` + "\n"))
	stream.Write([]byte(`{"event":"step_update","step_update":{"step_index":1,"state":"DONE","step_type":"tool","tool_name":"read_file"}}` + "\n"))
	// Tool 2
	stream.Write([]byte(`{"event":"step_update","step_update":{"step_index":2,"state":"ACTIVE","step_type":"tool","tool_name":"view_file"}}` + "\n"))
	stream.Write([]byte(`{"event":"step_update","step_update":{"step_index":2,"state":"DONE","step_type":"tool","tool_name":"view_file"}}` + "\n"))
	// Tool 3
	stream.Write([]byte(`{"event":"step_update","step_update":{"step_index":3,"state":"ACTIVE","step_type":"tool","tool_name":"grep_search"}}` + "\n"))
	stream.Write([]byte(`{"event":"step_update","step_update":{"step_index":3,"state":"DONE","step_type":"tool","tool_name":"grep_search"}}` + "\n"))

	if cancelled || stream.ToolBudgetExceeded || stream.ToolCalls != 3 {
		t.Fatalf("expected 3 tools within budget, cancelled=%v budgetExceeded=%v count=%d", cancelled, stream.ToolBudgetExceeded, stream.ToolCalls)
	}

	// Tool 4 exceeds budget
	stream.Write([]byte(`{"event":"step_update","step_update":{"step_index":4,"state":"ACTIVE","step_type":"tool","tool_name":"read_file"}}` + "\n"))

	if !cancelled {
		t.Fatal("expected cancel callback to be invoked on exceeding tool budget")
	}
	if !stream.ToolBudgetExceeded {
		t.Fatal("expected toolBudgetExceeded to be true")
	}

	out, failure, reason := stream.Finish()
	if out != "" || reason != "tool_budget_exceeded" || !strings.Contains(failure, "tool budget exceeded") {
		t.Fatalf("unexpected finish result: out=%q failure=%q reason=%q", out, failure, reason)
	}
}

func TestInspectionToolsRuntimeStream(t *testing.T) {
	tools := []string{
		"inspect_git_status",
		"inspect_git_log",
		"inspect_git_diff",
		"inspect_git_branches",
		"inspect_system_health",
		"inspect_typecheck",
		"search_web",
		"web_fetch",
		"http_request",
		"browser_fetch",
		"list_projects",
		"get_project",
		"get_github_connection",
		"list_github_repositories",
		"create_github_repository",
		"create_github_issue",
		"close_github_issue",
		"close_github_pull_request",
		"list_tasks",
		"get_task",
		"create_task_draft",
		"list_inbox_conversations",
		"get_inbox_messages",
		"list_contacts",
		"get_contact",
		"list_scheduled_jobs",
		"get_system_settings",
		"list_apps",
		"list_skills",
		"toggle_agent_skill",
		"inspect_database_query",
		"inspect_database_schema",
		"inspect_app_logs",
		"call_mcp_tool",
	}

	for _, name := range tools {
		t.Run(name, func(t *testing.T) {
			var labels []string
			stream := &Stream{Step: func(k, v string) { labels = append(labels, k+":"+v) }}
			for _, state := range []string{"ACTIVE", "DONE"} {
				row := map[string]any{
					"event": "step_update",
					"step_update": map[string]any{
						"step_index": 2,
						"state":      state,
						"step_type":  "tool",
						"tool_name":  name,
					},
				}
				b, _ := json.Marshal(row)
				stream.Write(append(b, '\n'))
			}
			stream.Write([]byte(`{"event":"result","result":{"status":"SUCCESS","response":"ok"}}` + "\n"))
			_, failure, _ := stream.Finish()
			if failure != "" {
				t.Fatalf("unexpected failure for safe tool %s: %s", name, failure)
			}
			if stream.UnsafeTool {
				t.Fatalf("tool %s should be allowed and not marked unsafe", name)
			}
			trace := strings.Join(labels, "\n")
			if !strings.Contains(trace, "runtime_tool_started") || !strings.Contains(trace, "runtime_tool_finished") {
				t.Fatalf("missing trace for tool %s: %s", name, trace)
			}
		})
	}
}

func TestInboxRuntimeStreamPrefixedMCPTools(t *testing.T) {
	prefixed := []string{
		"cuan-inspect/list_projects",
		"cuan-inspect:get_inbox_messages",
		"cuan-platform-mcp/list_tasks",
		"cuan-platform-mcp:inspect_database_query",
		"cuan-inspect/list_inbox_conversations",
		"cuan-inspect:get_system_settings",
	}
	for _, tool := range prefixed {
		t.Run(tool, func(t *testing.T) {
			var labels []string
			stream := &Stream{Step: func(k, v string) { labels = append(labels, k+":"+v) }}
			for _, state := range []string{"ACTIVE", "DONE"} {
				row := map[string]any{
					"event": "step_update",
					"step_update": map[string]any{
						"step_index": 2,
						"state":      state,
						"step_type":  "tool",
						"tool_name":  tool,
					},
				}
				b, _ := json.Marshal(row)
				stream.Write(append(b, '\n'))
			}
			stream.Write([]byte(`{"event":"result","result":{"status":"SUCCESS","response":"ok"}}` + "\n"))
			_, failure, _ := stream.Finish()
			if failure != "" {
				t.Fatalf("unexpected failure for prefixed MCP tool %s: %s", tool, failure)
			}
			if stream.UnsafeTool {
				t.Fatalf("prefixed tool %s should be allowed and safe", tool)
			}
			trace := strings.Join(labels, "\n")
			if !strings.Contains(trace, "runtime_tool_started") {
				t.Fatalf("missing trace for tool %s: %s", tool, trace)
			}
		})
	}
}

func TestInboxRuntimeStreamAdaptiveBatching(t *testing.T) {
	cancelled := false
	var traces []string
	stream := &Stream{
		MaxToolCalls:          3,
		AdaptiveBatching:      true,
		InspectionBatchFactor: 3,
		Cancel:                func() { cancelled = true },
		Step:                  func(k, v string) { traces = append(traces, k+":"+v) },
	}

	inspectionTools := []string{
		"read_file", "view_file", "grep_search",
		"list_dir", "find_by_name", "inspect_git_status",
		"inspect_git_log", "inspect_database_query", "inspect_system_health",
	}

	// 9 inspection calls should fit within 3 turn units (9 / 3 = 3)
	for i, tool := range inspectionTools {
		stepIdx := i + 1
		stream.Write([]byte(fmt.Sprintf(`{"event":"step_update","step_update":{"step_index":%d,"state":"ACTIVE","step_type":"tool","tool_name":"%s"}}`+"\n", stepIdx, tool)))
		stream.Write([]byte(fmt.Sprintf(`{"event":"step_update","step_update":{"step_index":%d,"state":"DONE","step_type":"tool","tool_name":"%s"}}`+"\n", stepIdx, tool)))
	}

	if cancelled || stream.ToolBudgetExceeded || stream.ToolCalls != 9 || stream.InspectionCalls != 9 {
		t.Fatalf("expected 9 inspection tools within adaptive budget, cancelled=%v budgetExceeded=%v count=%d", cancelled, stream.ToolBudgetExceeded, stream.ToolCalls)
	}

	// 10th tool call exceeds effective turn budget ((10+2)/3 = 4 > 3)
	stream.Write([]byte(`{"event":"step_update","step_update":{"step_index":10,"state":"ACTIVE","step_type":"tool","tool_name":"read_file"}}` + "\n"))

	if !cancelled {
		t.Fatal("expected cancel callback to be invoked on exceeding adaptive budget")
	}
	if !stream.ToolBudgetExceeded {
		t.Fatal("expected toolBudgetExceeded to be true")
	}
}

func TestInboxRuntimeStreamConsecutiveFailureLoopProtection(t *testing.T) {
	cancelled := false
	var traces []string
	stream := &Stream{
		MaxToolCalls:          10,
		AdaptiveBatching:      true,
		InspectionBatchFactor: 3,
		Cancel:                func() { cancelled = true },
		Step:                  func(k, v string) { traces = append(traces, k+":"+v) },
	}

	// Emit 5 consecutive errors on tool calls
	for i := 1; i <= 5; i++ {
		stream.Write([]byte(fmt.Sprintf(`{"event":"step_update","step_update":{"step_index":%d,"state":"ACTIVE","step_type":"tool","tool_name":"read_file"}}`+"\n", i)))
		stream.Write([]byte(fmt.Sprintf(`{"event":"step_update","step_update":{"step_index":%d,"state":"ERROR","step_type":"tool","tool_name":"read_file"}}`+"\n", i)))
	}

	if !cancelled || !stream.ToolBudgetExceeded {
		t.Fatalf("expected consecutive failure loop protection to trigger, cancelled=%v budgetExceeded=%v", cancelled, stream.ToolBudgetExceeded)
	}
	joined := strings.Join(traces, "\n")
	if !strings.Contains(joined, "Consecutive tool error loop detected") {
		t.Fatalf("expected consecutive error loop trace, got: %s", joined)
	}
}

func TestPublicWebRecoveryRetainsObservedFactsWithoutPrivateReads(t *testing.T) {
	t.Setenv("CUAN_TEST_SECRET", "private-sentinel-credential")
	s := &Stream{Details: inboxtool.NewRecorder("", CleanToolName, IsSafeTool)}
	events := []string{
		`{"event":"step_update","step_update":{"step_index":2,"state":"ACTIVE","step_type":"tool","tool_name":"call_mcp_tool","tool_info":{"parameters":{"ServerName":"cuan-inspect","ToolName":"web_fetch","Arguments":{"url":"https://example.com"}}}}}`,
		`{"event":"step_update","step_update":{"step_index":2,"state":"DONE","step_type":"tool","tool_name":"call_mcp_tool","tool_info":{"output":{"content":"Provider offers public IPv4 and IPv6","secret":"private-sentinel-credential"}}}}`,
		`{"event":"step_update","step_update":{"step_index":3,"state":"DONE","step_type":"tool","tool_name":"read_file","tool_info":{"parameters":{"Path":"private-notes.txt"},"output":"private-file-sentinel"}}}`,
	}
	for _, event := range events {
		s.Write([]byte(event + "\n"))
	}
	notes := s.PublicWebRecoveryContext()
	if !strings.Contains(notes, "Provider offers public IPv4 and IPv6") || !strings.Contains(notes, "https://example.com") {
		t.Fatal("lost completed web evidence", notes)
	}
	if strings.Contains(notes, "private-file-sentinel") || strings.Contains(notes, "private-sentinel-credential") {
		t.Fatal("private output entered research recovery")
	}
}

func TestInboxRuntimeStreamCapturesFinishPayload(t *testing.T) {
	s := &Stream{}
	event := `{"event":"step_update","step_update":{"step_index":1,"state":"DONE","step_type":"tool","tool_name":"finish","tool_info":{"parameters":{"decision":"pass","explanation":"All good"}}}}`
	s.Write([]byte(event + "\n"))

	raw, failure, reason := s.Finish()
	if failure != "" || reason != "" {
		t.Fatalf("expected clean finish from captured finish payload, got failure=%q reason=%q", failure, reason)
	}
	var res struct {
		Status   string `json:"status"`
		Response string `json:"response"`
	}
	if err := json.Unmarshal([]byte(raw), &res); err != nil || res.Status != "SUCCESS" {
		t.Fatalf("expected successful inboxAgyResult, got raw=%s, err=%v", raw, err)
	}
	if !strings.Contains(res.Response, "All good") {
		t.Fatalf("expected response to contain All good, got %s", res.Response)
	}
}

func TestInboxRuntimeStreamAllowsNativeSystemMessagesAndThoughts(t *testing.T) {
	stream := &Stream{
		Step: func(string, string) {},
	}
	events := []string{
		`{"event":"init","conversation_id":"11111111-2222-3333-4444-555555555555"}`,
		`{"event":"step_update","step_update":{"step_index":0,"state":"DONE","step_type":"user_input"}}`,
		`{"event":"step_update","step_update":{"step_index":1,"state":"DONE","step_type":"system_message","text":"You have read 7 files in this turn."}}`,
		`{"event":"step_update","step_update":{"step_index":2,"state":"DONE","step_type":"thought","text":"Thinking about user request..."}}`,
		`{"event":"step_update","step_update":{"step_index":3,"state":"DONE","step_type":"system","text":"System event notification."}}`,
		`{"event":"step_update","step_update":{"step_index":4,"state":"DONE","step_type":"tool","tool_name":"read_file","tool_info":{"parameters":{"Path":"web/src/features/inbox/InboxView.tsx"}}}}`,
		`{"event":"step_update","step_update":{"step_index":5,"state":"DONE","step_type":"tool","tool_name":"finish","tool_info":{"parameters":{"reply":"Jawaban lengkap","topic_title":"","action":null}}}}`,
		`{"event":"result","result":{"status":"SUCCESS","response":"{\"reply\":\"Jawaban lengkap\",\"topic_title\":\"\",\"action\":null}"}}`,
	}
	for _, ev := range events {
		stream.Write([]byte(ev + "\n"))
	}
	raw, failure, reason := stream.Finish()
	if stream.UnsafeTool {
		t.Fatalf("expected unsafeTool=false for benign system/thought events, got unsafeTool=true")
	}
	if failure != "" {
		t.Fatalf("expected clean finish, got failure=%s, reason=%s", failure, reason)
	}
	var res struct {
		Status   string `json:"status"`
		Response string `json:"response"`
	}
	if err := json.Unmarshal([]byte(raw), &res); err != nil || res.Status != "SUCCESS" || res.Response == "" {
		t.Fatalf("failed to decode valid reply: raw=%s err=%v", raw, err)
	}
}

func TestInboxRuntimeStreamDirectCoordinatorAllowsAttachmentsAndFinish(t *testing.T) {
	// Scenario: directCoordinator with 1 attachment => maxToolCalls = 2, disallowTools = false
	stream := &Stream{
		Step:         func(string, string) {},
		MaxToolCalls: 2,
	}
	events := []string{
		`{"event":"init","conversation_id":"11111111-2222-3333-4444-555555555555"}`,
		`{"event":"step_update","step_update":{"step_index":0,"state":"DONE","step_type":"user_input"}}`,
		`{"event":"step_update","step_update":{"step_index":1,"state":"DONE","step_type":"tool","tool_name":"read_file","tool_info":{"parameters":{"Path":"attachment.jpg"}}}}`,
		`{"event":"step_update","step_update":{"step_index":2,"state":"DONE","step_type":"tool","tool_name":"finish","tool_info":{"parameters":{"reply":"Jawaban visual","topic_title":"","action":null}}}}`,
		`{"event":"result","result":{"status":"SUCCESS","response":"{\"reply\":\"Jawaban visual\",\"topic_title\":\"\",\"action\":null}"}}`,
	}
	for _, ev := range events {
		stream.Write([]byte(ev + "\n"))
	}
	raw, failure, reason := stream.Finish()
	if stream.UnsafeTool || stream.ToolBudgetExceeded {
		t.Fatalf("expected valid execution, got unsafeTool=%v, toolBudgetExceeded=%v", stream.UnsafeTool, stream.ToolBudgetExceeded)
	}
	if failure != "" {
		t.Fatalf("expected clean finish, got failure=%s, reason=%s", failure, reason)
	}
	var res struct {
		Status   string `json:"status"`
		Response string `json:"response"`
	}
	if err := json.Unmarshal([]byte(raw), &res); err != nil || res.Status != "SUCCESS" || res.Response == "" {
		t.Fatalf("failed to decode valid reply: raw=%s err=%v", raw, err)
	}
}

func TestInboxRuntimeStreamProgressiveDeltasNoFinishDuplicate(t *testing.T) {
	var deltas []string
	stream := &Stream{
		Step: func(string, string) {},
		OnDelta: func(d string) {
			deltas = append(deltas, d)
		},
	}
	events := []string{
		`{"event":"init","conversation_id":"11111111-2222-3333-4444-555555555555"}`,
		`{"event":"step_update","step_update":{"step_index":0,"state":"DONE","step_type":"user_input"}}`,
		`{"event":"step_update","step_update":{"step_index":1,"state":"ACTIVE","step_type":"agent_response","text_delta":"{\"reply\":\"Halo "}}`,
		`{"event":"step_update","step_update":{"step_index":1,"state":"ACTIVE","step_type":"agent_response","text_delta":"dunia!\",\"topic_title\":\"\",\"action\":null}"}}`,
		`{"event":"step_update","step_update":{"step_index":2,"state":"DONE","step_type":"tool","tool_name":"finish","tool_info":{"parameters":{"reply":"Halo dunia!","topic_title":"","action":null}}}}`,
		`{"event":"result","result":{"status":"SUCCESS","response":"{\"reply\":\"Halo dunia!\",\"topic_title\":\"\",\"action\":null}"}}`,
	}
	for _, ev := range events {
		stream.Write([]byte(ev + "\n"))
	}
	raw, failure, reason := stream.Finish()
	if failure != "" {
		t.Fatalf("expected clean finish, got failure=%s, reason=%s", failure, reason)
	}
	var res struct {
		Status   string `json:"status"`
		Response string `json:"response"`
	}
	if err := json.Unmarshal([]byte(raw), &res); err != nil || res.Status != "SUCCESS" || !strings.Contains(res.Response, "Halo dunia!") {
		t.Fatalf("expected reply to contain 'Halo dunia!', got raw=%q err=%v", raw, err)
	}

	combinedDelta := strings.Join(deltas, "")
	if combinedDelta != "Halo dunia!" {
		t.Fatalf("expected combined deltas to equal 'Halo dunia!', got %q (deltas: %#v)", combinedDelta, deltas)
	}
	if len(deltas) != 2 {
		t.Fatalf("expected exactly 2 deltas during progressive streaming without finish duplication, got %d: %#v", len(deltas), deltas)
	}
}

func TestInboxRuntimeStreamAttachmentOnlyToolsRejectsNonAttachmentTools(t *testing.T) {
	canceled := false
	stream := &Stream{
		Step:                func(string, string) {},
		MaxToolCalls:        2,
		AttachmentOnlyTools: true,
		Cancel:              func() { canceled = true },
	}
	stream.Write([]byte(`{"event":"step_update","step_update":{"step_index":1,"state":"DONE","step_type":"tool","tool_name":"grep_search"}}` + "\n"))
	if !canceled || !stream.ToolBudgetExceeded {
		t.Fatalf("expected grep_search to be rejected in attachmentOnlyTools mode, canceled=%v toolBudgetExceeded=%v", canceled, stream.ToolBudgetExceeded)
	}
}
