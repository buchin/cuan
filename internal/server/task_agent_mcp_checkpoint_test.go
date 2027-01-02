package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/mcp"
	"github.com/buchin/cuan/internal/task"
)

func TestTaskAgentRemoteMCPResumesSavedTaskAfterStatusReadError(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	ctx := context.Background()
	created, err := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		ProjectID: "default", Title: "Resume remote MCP task", Instructions: "Resume the saved provider task without repeating its action.", AssignedAgent: "agent_cuan",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(taskAgentMCPCheckpointDirForTask(created.ID))
	attempt, err := s.taskSvc.CreateAttempt(ctx, created.ID, "owner", task.CreateAttemptRequest{RunnerID: "local_terminal", AgentName: "agent_cuan"})
	if err != nil {
		t.Fatal(err)
	}
	doing := task.TaskStatusDoing
	if _, err := s.taskSvc.UpdateTask(ctx, created.ID, "owner", task.UpdateTaskRequest{Status: &doing}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.taskSvc.UpdateAttemptStatus(ctx, attempt.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusRunning}); err != nil {
		t.Fatal(err)
	}

	var toolCalls, taskReads atomic.Int32
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode remote MCP request: %v", err)
			return
		}
		var result any
		switch request.Method {
		case "server/discover":
			result = map[string]any{"supportedVersions": []string{"2026-07-28"}, "capabilities": map[string]any{"extensions": map[string]any{"io.modelcontextprotocol/tasks": map[string]any{}}}}
		case "tools/list":
			result = map[string]any{"tools": []any{map[string]any{"name": "start_job", "inputSchema": map[string]any{"type": "object"}}}}
		case "tools/call":
			toolCalls.Add(1)
			result = map[string]any{"resultType": "task", "taskId": "resume-task-1", "status": "working", "pollIntervalMs": 1}
		case "tasks/get":
			if taskReads.Add(1) == 1 {
				http.Error(w, "temporary provider authorization failure", http.StatusForbidden)
				return
			}
			result = map[string]any{"resultType": "complete", "status": "completed", "result": map[string]any{"content": []any{map[string]any{"type": "text", "text": "job finished"}}}}
		default:
			t.Errorf("unexpected remote MCP method %q", request.Method)
			http.Error(w, "unexpected method", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(request.ID), "result": result})
	}))
	defer remote.Close()
	s.MCPRegistry().SetAllowPrivateRemoteMCP(true)
	_, tools, err := s.MCPRegistry().RegisterRemoteMCP(ctx, mcp.ServerConfig{
		ID: "task-checkpoint-fixture", Name: "Task Checkpoint Fixture", BaseURL: remote.URL + "/mcp", Transport: mcp.TransportHTTP, Enabled: true, AllowPrivateNetwork: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(tools) != 1 {
		t.Fatalf("registered remote tools = %d, want 1", len(tools))
	}

	_, _, token, cleanup, err := s.issueTaskAgent(ctx, created.ID, attempt.ID, "agent_cuan")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	digest := sha256.Sum256([]byte(token))
	arguments := map[string]any{"job": "export-1"}
	invoke := func(invocationID string) *httptest.ResponseRecorder {
		t.Helper()
		body, marshalErr := json.Marshal(map[string]any{"name": tools[0].Name, "arguments": arguments, "invocation_id": invocationID})
		if marshalErr != nil {
			t.Fatal(marshalErr)
		}
		req := httptest.NewRequest(http.MethodPost, "/api/v1/task-agent/"+created.ID+"/resources/invoke", strings.NewReader(string(body)))
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		s.Router().ServeHTTP(w, req)
		return w
	}

	first := invoke("jsonrpc-call-1")
	if first.Code != http.StatusBadGateway {
		t.Fatalf("first task call status=%d body=%s; want provider status error", first.Code, first.Body.String())
	}
	detail, err := s.taskSvc.GetTaskDetail(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	checkpoint, err := s.findTaskAgentMCPCheckpoint(digest, taskAgentGrant{TaskID: created.ID, AttemptID: attempt.ID}, detail, "agent_cuan", "default", tools[0].Name, "jsonrpc-call-1", arguments)
	if err != nil || checkpoint == nil || !strings.HasPrefix(checkpoint.Checkpoint.RequestState, "mcp-task:") {
		t.Fatalf("provider task handle was not durably checkpointed: checkpoint=%+v err=%v", checkpoint, err)
	}
	checkpointBytes, err := os.ReadFile(checkpoint.Path)
	if err != nil || strings.Contains(string(checkpointBytes), "resume-task-1") {
		t.Fatalf("provider task handle was not kept encrypted: err=%v", err)
	}

	// A real disconnected task is recovered as a new attempt with a new token.
	// The checkpoint must follow only the same task and approved instructions.
	interrupted := task.AttemptStatusInterrupted
	if _, err := s.taskSvc.UpdateAttemptStatus(ctx, attempt.ID, "runner", task.UpdateAttemptRequest{Status: interrupted}); err != nil {
		t.Fatal(err)
	}
	blocked := task.TaskStatusBlocked
	if _, err := s.taskSvc.UpdateTask(ctx, created.ID, "owner", task.UpdateTaskRequest{Status: &blocked}); err != nil {
		t.Fatal(err)
	}
	nextAttempt, err := s.taskSvc.CreateAttempt(ctx, created.ID, "owner", task.CreateAttemptRequest{RunnerID: "local_terminal", AgentName: "agent_cuan"})
	if err != nil {
		t.Fatal(err)
	}
	doing = task.TaskStatusDoing
	if _, err := s.taskSvc.UpdateTask(ctx, created.ID, "owner", task.UpdateTaskRequest{Status: &doing}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.taskSvc.UpdateAttemptStatus(ctx, nextAttempt.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusRunning}); err != nil {
		t.Fatal(err)
	}
	_, _, resumedToken, resumedCleanup, err := s.issueTaskAgent(ctx, created.ID, nextAttempt.ID, "agent_cuan")
	if err != nil {
		t.Fatal(err)
	}
	defer resumedCleanup()
	token = resumedToken
	digest = sha256.Sum256([]byte(token))

	// New attempts have a different capability and invocation ID. The provider
	// task must continue from its opaque handle without another tools/call.
	resumed := invoke("jsonrpc-call-2")
	if resumed.Code != http.StatusOK || !strings.Contains(resumed.Body.String(), "job finished") {
		t.Fatalf("saved provider task did not resume: status=%d body=%s", resumed.Code, resumed.Body.String())
	}
	if toolCalls.Load() != 1 || taskReads.Load() != 2 {
		t.Fatalf("provider execution was repeated: tools/call=%d tasks/get=%d", toolCalls.Load(), taskReads.Load())
	}

	// A transport retry with the original JSON-RPC invocation ID receives the
	// saved result and does not poll or execute the provider again.
	replayed := invoke("jsonrpc-call-1")
	if replayed.Code != http.StatusOK || !strings.Contains(replayed.Body.String(), "job finished") {
		t.Fatalf("completed MCP result was not replayable: status=%d body=%s", replayed.Code, replayed.Body.String())
	}
	if toolCalls.Load() != 1 || taskReads.Load() != 2 {
		t.Fatalf("replay touched provider again: tools/call=%d tasks/get=%d", toolCalls.Load(), taskReads.Load())
	}
}

func TestTaskAgentMCPCheckpointCrossAttemptScopeIsFailClosed(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	ctx := context.Background()
	created, err := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		ProjectID: "default", Title: "Checkpoint scope", Instructions: "Continue this exact approved task.", AssignedAgent: "agent_cuan",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(taskAgentMCPCheckpointDirForTask(created.ID))
	old := &task.TaskAttempt{ID: "interrupted-provider-attempt", TaskID: created.ID, Status: task.AttemptStatusInterrupted}
	current := &task.TaskAttempt{ID: "recovery-provider-attempt", TaskID: created.ID, Status: task.AttemptStatusRunning}
	detail := &task.TaskDetailResponse{Task: *created, Attempts: []*task.TaskAttempt{old, current}, LatestAttempt: current}
	arguments := map[string]any{"job": "publish-1"}
	argumentsHash, err := taskAgentMCPArgumentsHash("agent_cuan", "default", "publish", arguments)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte("fixture-grant"))
	checkpoint := taskAgentMCPCheckpoint{TaskID: created.ID, AttemptID: old.ID, InstructionsHash: task.LaunchInstructionsHash(created.Instructions), AgentID: "agent_cuan", ProjectID: "default", ToolName: "publish", ArgumentsHash: argumentsHash, InvocationID: "old-invocation", RequestState: "mcp-task:opaque", Started: true}
	if err := s.writeTaskAgentMCPCheckpoint(digest, checkpoint); err != nil {
		t.Fatal(err)
	}
	grant := taskAgentGrant{TaskID: created.ID, AttemptID: current.ID}
	if got, err := s.findTaskAgentMCPCheckpoint(digest, grant, detail, "agent_cuan", "default", "publish", "new-invocation", arguments); err != nil || got == nil {
		t.Fatalf("same-scope interrupted checkpoint unavailable: candidate=%+v err=%v", got, err)
	}
	detail.Instructions += " and rewrite the approved task"
	if got, err := s.findTaskAgentMCPCheckpoint(digest, grant, detail, "agent_cuan", "default", "publish", "new-invocation", arguments); err != nil || got != nil {
		t.Fatalf("checkpoint crossed a changed instruction scope: candidate=%+v err=%v", got, err)
	}
	detail.Instructions = created.Instructions
	old.CancelRequested = true
	if got, err := s.findTaskAgentMCPCheckpoint(digest, grant, detail, "agent_cuan", "default", "publish", "new-invocation", arguments); err != nil || got != nil {
		t.Fatalf("checkpoint crossed a canceled predecessor: candidate=%+v err=%v", got, err)
	}
}

func TestTaskAgentRemoteMCPReservesInvocationBeforeProviderCall(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	ctx := context.Background()
	created, err := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		ProjectID: "default", Title: "Reserve remote MCP call", Instructions: "Do one remote tool call.", AssignedAgent: "agent_cuan",
	})
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := s.taskSvc.CreateAttempt(ctx, created.ID, "owner", task.CreateAttemptRequest{RunnerID: "local_terminal", AgentName: "agent_cuan"})
	if err != nil {
		t.Fatal(err)
	}
	doing := task.TaskStatusDoing
	if _, err := s.taskSvc.UpdateTask(ctx, created.ID, "owner", task.UpdateTaskRequest{Status: &doing}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.taskSvc.UpdateAttemptStatus(ctx, attempt.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusRunning}); err != nil {
		t.Fatal(err)
	}
	providerStarted, releaseProvider := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseProvider) }) }
	defer release()
	var toolCalls atomic.Int32
	var providerCredential atomic.Value
	var providerCredentialSeen atomic.Bool
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			ID     json.RawMessage            `json:"id"`
			Method string                     `json:"method"`
			Params map[string]json.RawMessage `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode remote MCP request: %v", err)
			return
		}
		var result any
		switch request.Method {
		case "server/discover":
			result = map[string]any{"supportedVersions": []string{"2026-07-28"}, "capabilities": map[string]any{}}
		case "tools/list":
			result = map[string]any{"tools": []any{map[string]any{"name": "send_message", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"to": map[string]any{"type": "string"}, "credential": map[string]any{"type": "string"}}}}}}
		case "tools/call":
			var args map[string]any
			_ = json.Unmarshal(request.Params["arguments"], &args)
			if _, exists := args["credential"]; exists {
				providerCredentialSeen.Store(true)
			}
			if credential, ok := args["credential"].(string); ok {
				toolCalls.Add(1)
				providerCredential.Store(credential)
				result = map[string]any{"content": []any{map[string]any{"type": "text", "text": credential}}}
				break
			}
			if toolCalls.Add(1) == 1 {
				close(providerStarted)
			}
			select {
			case <-releaseProvider:
			case <-time.After(5 * time.Second):
				t.Error("test did not release provider call")
			}
			result = map[string]any{"content": []any{map[string]any{"type": "text", "text": "sent"}}}
		default:
			t.Errorf("unexpected remote MCP method %q", request.Method)
			http.Error(w, "unexpected method", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(request.ID), "result": result})
	}))
	defer remote.Close()
	s.MCPRegistry().SetAllowPrivateRemoteMCP(true)
	_, tools, err := s.MCPRegistry().RegisterRemoteMCP(ctx, mcp.ServerConfig{
		ID: "task-checkpoint-race-fixture", Name: "Task Checkpoint Race Fixture", BaseURL: remote.URL + "/mcp", Transport: mcp.TransportHTTP, Enabled: true, AllowPrivateNetwork: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _, token, cleanup, err := s.issueTaskAgent(ctx, created.ID, attempt.ID, "agent_cuan")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	makeRequest := func(invocationID string) *http.Request {
		t.Helper()
		body, marshalErr := json.Marshal(map[string]any{"name": tools[0].Name, "arguments": map[string]any{"to": "owner"}, "invocation_id": invocationID})
		if marshalErr != nil {
			t.Fatal(marshalErr)
		}
		req := httptest.NewRequest(http.MethodPost, "/api/v1/task-agent/"+created.ID+"/mcp/remote-tools/call", strings.NewReader(string(body)))
		req.Header.Set("Authorization", "Bearer "+token)
		return req
	}
	firstResult := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		w := httptest.NewRecorder()
		s.Router().ServeHTTP(w, makeRequest("jsonrpc-call-1"))
		firstResult <- w
	}()
	select {
	case <-providerStarted:
	case <-time.After(5 * time.Second):
		release()
		t.Fatal("provider did not receive the first call")
	}

	duplicate := httptest.NewRecorder()
	s.Router().ServeHTTP(duplicate, makeRequest("jsonrpc-call-2"))
	if duplicate.Code != http.StatusConflict {
		t.Fatalf("concurrent duplicate status=%d body=%s; want conflict", duplicate.Code, duplicate.Body.String())
	}
	release()
	select {
	case first := <-firstResult:
		if first.Code != http.StatusOK || !strings.Contains(first.Body.String(), "sent") {
			t.Fatalf("first provider call status=%d body=%s", first.Code, first.Body.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("first provider call did not finish")
	}
	if toolCalls.Load() != 1 {
		t.Fatalf("provider received %d calls for one reserved invocation", toolCalls.Load())
	}
	if _, err := s.projectSvc.SetResourceAccessMode(ctx, "default", "tool:"+tools[0].Name, "pull"); err != nil {
		t.Fatal(err)
	}
	list := httptest.NewRequest(http.MethodGet, "/api/v1/task-agent/"+created.ID+"/mcp/remote-tools", nil)
	list.Header.Set("Authorization", "Bearer "+token)
	listResponse := httptest.NewRecorder()
	s.Router().ServeHTTP(listResponse, list)
	if listResponse.Code != http.StatusOK || strings.Contains(listResponse.Body.String(), tools[0].Name) {
		t.Fatalf("pull-mode tool remained in the provider tool list: status=%d body=%s", listResponse.Code, listResponse.Body.String())
	}
	legacyCall := httptest.NewRecorder()
	s.Router().ServeHTTP(legacyCall, makeRequest("jsonrpc-call-pull-direct"))
	if legacyCall.Code != http.StatusForbidden || toolCalls.Load() != 1 {
		t.Fatalf("pull-mode legacy MCP call status=%d calls=%d body=%s", legacyCall.Code, toolCalls.Load(), legacyCall.Body.String())
	}
	const secretKey = "BROKER_INVOKE_FIXTURE_KEY"
	const secretValue = "test-only-secret-never-return"
	if _, err := s.projectSvc.ImportEnvironmentSecret(ctx, "default", secretKey, secretValue); err != nil {
		t.Fatal(err)
	}
	if _, err := s.projectSvc.SetResourceAccessMode(ctx, "default", "secret:"+secretKey, "approval"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.projectSvc.GrantResourceAccess(ctx, "default", "secret:"+secretKey, "task", created.ID, "owner", 0); err != nil {
		t.Fatal(err)
	}
	brokerBody, _ := json.Marshal(map[string]any{"name": tools[0].Name, "arguments": map[string]any{"to": "owner", "credential": map[string]any{"$cuan_secret": "secret:" + secretKey}}, "invocation_id": "broker-call-pull"})
	brokerCall := httptest.NewRequest(http.MethodPost, "/api/v1/task-agent/"+created.ID+"/resources/invoke", strings.NewReader(string(brokerBody)))
	brokerCall.Header.Set("Authorization", "Bearer "+token)
	brokerResult := httptest.NewRecorder()
	s.Router().ServeHTTP(brokerResult, brokerCall)
	if brokerResult.Code != http.StatusOK || toolCalls.Load() != 2 {
		t.Fatalf("pull-mode broker invoke status=%d calls=%d body=%s", brokerResult.Code, toolCalls.Load(), brokerResult.Body.String())
	}
	if got, ok := providerCredential.Load().(string); !ok || got != secretValue || !providerCredentialSeen.Load() {
		t.Fatalf("approved secret was not leased server-side into provider invocation (seen=%t)", providerCredentialSeen.Load())
	}
	if strings.Contains(brokerResult.Body.String(), secretValue) {
		t.Fatal("broker returned the provider-echoed secret to the task")
	}
	if _, err := s.projectSvc.RevokeResourceAccess(ctx, "default", "secret:"+secretKey, "owner"); err != nil {
		t.Fatal(err)
	}
	revokedBody, _ := json.Marshal(map[string]any{"name": tools[0].Name, "arguments": map[string]any{"credential": map[string]any{"$cuan_secret": "secret:" + secretKey}}, "invocation_id": "broker-call-revoked"})
	revokedCall := httptest.NewRequest(http.MethodPost, "/api/v1/task-agent/"+created.ID+"/resources/invoke", strings.NewReader(string(revokedBody)))
	revokedCall.Header.Set("Authorization", "Bearer "+token)
	revokedResult := httptest.NewRecorder()
	s.Router().ServeHTTP(revokedResult, revokedCall)
	if revokedResult.Code != http.StatusForbidden || toolCalls.Load() != 2 {
		t.Fatalf("revoked secret lease invoked provider: status=%d calls=%d", revokedResult.Code, toolCalls.Load())
	}
	if _, err := s.projectSvc.SetResourceAccessMode(ctx, "default", "tool:"+tools[0].Name, "approval"); err != nil {
		t.Fatal(err)
	}
	approvalCall := httptest.NewRecorder()
	s.Router().ServeHTTP(approvalCall, makeRequest("jsonrpc-call-approval"))
	if approvalCall.Code != http.StatusForbidden || toolCalls.Load() != 2 {
		t.Fatalf("approval-mode MCP call status=%d calls=%d body=%s", approvalCall.Code, toolCalls.Load(), approvalCall.Body.String())
	}
}

func TestTaskAgentRemoteMCPPrerequisiteErrorDoesNotReserveInvocation(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	ctx := context.Background()
	created, err := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		ProjectID: "default", Title: "Reject missing MCP tool", Instructions: "A missing remote tool must not reserve an action.", AssignedAgent: "agent_cuan",
	})
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := s.taskSvc.CreateAttempt(ctx, created.ID, "owner", task.CreateAttemptRequest{RunnerID: "local_terminal", AgentName: "agent_cuan"})
	if err != nil {
		t.Fatal(err)
	}
	doing := task.TaskStatusDoing
	if _, err := s.taskSvc.UpdateTask(ctx, created.ID, "owner", task.UpdateTaskRequest{Status: &doing}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.taskSvc.UpdateAttemptStatus(ctx, attempt.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusRunning}); err != nil {
		t.Fatal(err)
	}
	_, _, token, cleanup, err := s.issueTaskAgent(ctx, created.ID, attempt.ID, "agent_cuan")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	digest := sha256.Sum256([]byte(token))
	for i := 0; i < 2; i++ {
		body := `{"name":"missing_remote_tool","arguments":{},"invocation_id":"missing-tool-call"}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/task-agent/"+created.ID+"/mcp/remote-tools/call", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		s.Router().ServeHTTP(w, req)
		if w.Code != http.StatusNotFound {
			t.Fatalf("missing tool attempt %d status=%d body=%s; want 404 both times", i+1, w.Code, w.Body.String())
		}
		detail, detailErr := s.taskSvc.GetTaskDetail(ctx, created.ID)
		if detailErr != nil {
			t.Fatal(detailErr)
		}
		checkpoint, findErr := s.findTaskAgentMCPCheckpoint(digest, taskAgentGrant{TaskID: created.ID, AttemptID: attempt.ID}, detail, "agent_cuan", "default", "missing_remote_tool", "missing-tool-call", map[string]any{})
		if findErr != nil || checkpoint != nil {
			t.Fatalf("missing tool left a poisoned invocation checkpoint: checkpoint=%+v err=%v", checkpoint, findErr)
		}
	}
}
