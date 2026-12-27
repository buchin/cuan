package server

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/mcp"
)

func TestInboxMCPTaskCheckpointResumesInterruptedCallWithoutRecreatingIt(t *testing.T) {
	ctx := context.Background()
	repo := db.NewMemoryProjectStudioRepository()
	roomID := "room-mcp-task"
	toolName := "dojo__render_report"
	args := map[string]any{"report_id": "r-17", "format": "pdf"}
	requestState := "mcp-task:v1:1000:cHJvdmlkZXItdGFzay0xNw"

	first := db.InboxRequest{RoomID: roomID, RequestID: "request-original", MessageID: db.GenerateUUID(), ReplyID: db.GenerateUUID(), State: "running", CreatedAt: time.Now().UTC(), Deadline: time.Now().Add(time.Minute)}
	firstMessage := &db.ProjectMessage{ID: first.MessageID, RoomID: roomID, AuthorType: "user", Content: "Create my report", CreatedAt: first.CreatedAt}
	if _, fresh, err := repo.AcceptInboxRequest(ctx, first, firstMessage); err != nil || !fresh {
		t.Fatalf("accept original Inbox request: fresh=%t error=%v", fresh, err)
	}
	lifecycle := db.InboxLifecycleRepository(repo)
	inputResponses := map[string]any{"confirm": map[string]any{"action": "accept", "note": "Owner approved"}}
	firstScope := inboxMCPTaskCheckpointScope{RoomID: roomID, RequestID: first.RequestID, RootRequestID: first.RequestID, AgentID: "agent_cuan", ProjectID: "project-a", ToolName: toolName, InvocationID: `"call-1"`, Arguments: args}
	if err := appendInboxMCPTaskCheckpoint(lifecycle, firstScope, mcp.TaskCheckpoint{RequestState: requestState, InputResponses: inputResponses}); err != nil {
		t.Fatalf("save original provider task handle: %v", err)
	}
	for i := 0; i < 150; i++ {
		if err := lifecycle.AppendInboxStep(ctx, roomID, first.RequestID, "context", "ordinary activity"); err != nil {
			t.Fatalf("append post-checkpoint activity: %v", err)
		}
	}

	requests, err := repo.ListInboxRequests(ctx, roomID)
	if err != nil || len(requests) != 1 || len(requests[0].Steps) == 0 {
		t.Fatalf("saved provider task checkpoint missing: requests=%+v error=%v", requests, err)
	}
	if strings.Contains(requests[0].Steps[0].Text, requestState) {
		t.Fatal("provider task continuation was stored in plaintext")
	}
	checkpointVisible := false
	for _, step := range visibleInboxSteps(requests[0].Steps) {
		if step.Kind == inboxMCPTaskCheckpointKind {
			checkpointVisible = true
		}
	}
	if checkpointVisible {
		t.Fatal("encrypted provider task checkpoint was exposed in the Owner activity projection")
	}

	first.State = "interrupted"
	if err := repo.FinishInboxRequest(ctx, first, nil); err != nil {
		t.Fatalf("mark original request interrupted: %v", err)
	}
	second := db.InboxRequest{RoomID: roomID, RequestID: "request-recovery", MessageID: db.GenerateUUID(), ReplyID: db.GenerateUUID(), State: "running", CreatedAt: time.Now().UTC(), Deadline: time.Now().Add(time.Minute)}
	secondMessage := &db.ProjectMessage{ID: second.MessageID, RoomID: roomID, AuthorType: "user", Content: "Continue the report", CreatedAt: second.CreatedAt}
	if _, fresh, err := repo.AcceptInboxRequest(ctx, second, secondMessage); err != nil || !fresh {
		t.Fatalf("accept recovery Inbox request: fresh=%t error=%v", fresh, err)
	}

	secondScope := inboxMCPTaskCheckpointScope{RoomID: roomID, RequestID: second.RequestID, AgentID: "agent_cuan", ProjectID: "project-a", ToolName: toolName, InvocationID: `"call-9"`, Arguments: args}
	candidate, err := findInboxMCPTaskCheckpoint(ctx, repo, secondScope)
	if err != nil || candidate == nil || candidate.Checkpoint.RequestState != requestState || candidate.Checkpoint.RootRequestID != first.RequestID {
		t.Fatalf("interrupted MCP task was not found for safe continuation: candidate=%+v error=%v", candidate, err)
	}
	if !sameMCPInputResponses(candidate.Checkpoint.InputResponses, inputResponses) {
		t.Fatalf("saved Owner input did not survive interruption: %#v", candidate.Checkpoint.InputResponses)
	}
	if candidate.Checkpoint.InvocationID != `"call-1"` {
		t.Fatalf("recovery must retain the original tool invocation identity, got %q", candidate.Checkpoint.InvocationID)
	}

	completedResponse := &mcp.ToolCallResponse{ResultType: "complete", Content: []mcp.ToolContent{{Type: "text", Text: "Report is ready"}}}
	secondScope.RootRequestID = candidate.Checkpoint.RootRequestID
	secondScope.InvocationID = candidate.Checkpoint.InvocationID
	if err := appendInboxMCPTaskCheckpoint(lifecycle, secondScope, mcp.TaskCheckpoint{RequestState: requestState, Response: completedResponse}); err != nil {
		t.Fatalf("save completed provider task state: %v", err)
	}
	second.State = "interrupted"
	if err := repo.FinishInboxRequest(ctx, second, nil); err != nil {
		t.Fatalf("mark request interrupted after provider completion: %v", err)
	}
	third, err := findInboxMCPTaskCheckpoint(ctx, repo, inboxMCPTaskCheckpointScope{RoomID: roomID, RequestID: "request-new-work", AgentID: "agent_cuan", ProjectID: "project-a", ToolName: toolName, InvocationID: `"call-new"`, Arguments: args})
	if err != nil || third == nil || !third.Checkpoint.Complete || third.Checkpoint.Response == nil || third.Checkpoint.Response.Content[0].Text != "Report is ready" {
		t.Fatalf("interrupted reply should recover the saved completed result: candidate=%+v error=%v", third, err)
	}
}
