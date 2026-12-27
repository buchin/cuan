package inboxmcp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/mcp"
)

const (
	TaskCheckpointKind     = "mcp_task_checkpoint"
	TaskCheckpointPrefix   = "cuan-mcp-task-checkpoint:v1:"
	TaskCheckpointMaxBytes = 64 * 1024
)

// TaskCheckpoint stores encrypted continuation state for an in-flight MCP task.
type TaskCheckpoint struct {
	RootRequestID  string                `json:"root_request_id"`
	AgentID        string                `json:"agent_id"`
	ProjectID      string                `json:"project_id"`
	ToolName       string                `json:"tool_name"`
	ArgumentsHash  string                `json:"arguments_hash"`
	InvocationID   string                `json:"invocation_id,omitempty"`
	RequestState   string                `json:"request_state"`
	InputResponses map[string]any        `json:"input_responses,omitempty"`
	Response       *mcp.ToolCallResponse `json:"response,omitempty"`
	Complete       bool                  `json:"complete,omitempty"`
}

// TaskCandidate represents a matching prior MCP task checkpoint.
type TaskCandidate struct {
	RequestID  string
	State      string
	Exact      bool
	Checkpoint TaskCheckpoint
}

// ArgumentsHash returns a deterministic SHA-256 hash of an MCP tool call.
func ArgumentsHash(agentID, projectID, toolName string, arguments map[string]any) (string, error) {
	if arguments == nil {
		arguments = map[string]any{}
	}
	raw, err := json.Marshal(struct {
		AgentID   string         `json:"agent_id"`
		ProjectID string         `json:"project_id"`
		ToolName  string         `json:"tool_name"`
		Arguments map[string]any `json:"arguments"`
	}{strings.TrimSpace(agentID), strings.TrimSpace(projectID), strings.TrimSpace(toolName), arguments})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// SealTaskCheckpoint encrypts and bounds a task checkpoint payload.
func SealTaskCheckpoint(checkpoint TaskCheckpoint) (string, error) {
	if strings.TrimSpace(checkpoint.RootRequestID) == "" || strings.TrimSpace(checkpoint.ToolName) == "" || strings.TrimSpace(checkpoint.ArgumentsHash) == "" || strings.TrimSpace(checkpoint.RequestState) == "" {
		return "", errors.New("MCP task checkpoint is incomplete")
	}
	raw, err := json.Marshal(checkpoint)
	if err != nil {
		return "", err
	}
	if len(raw) > TaskCheckpointMaxBytes {
		return "", fmt.Errorf("MCP task checkpoint exceeds %d bytes", TaskCheckpointMaxBytes)
	}
	sealed, err := agent.EncryptCredential(string(raw))
	if err != nil {
		return "", err
	}
	return TaskCheckpointPrefix + sealed, nil
}

// OpenTaskCheckpoint decrypts and validates a sealed checkpoint payload.
func OpenTaskCheckpoint(raw string) (TaskCheckpoint, error) {
	if !strings.HasPrefix(raw, TaskCheckpointPrefix) {
		return TaskCheckpoint{}, errors.New("invalid MCP task checkpoint")
	}
	plain, err := agent.DecryptCredential(strings.TrimPrefix(raw, TaskCheckpointPrefix))
	if err != nil {
		return TaskCheckpoint{}, err
	}
	var checkpoint TaskCheckpoint
	if err := json.Unmarshal([]byte(plain), &checkpoint); err != nil {
		return TaskCheckpoint{}, err
	}
	if strings.TrimSpace(checkpoint.RootRequestID) == "" || strings.TrimSpace(checkpoint.ToolName) == "" || strings.TrimSpace(checkpoint.ArgumentsHash) == "" || strings.TrimSpace(checkpoint.RequestState) == "" {
		return TaskCheckpoint{}, errors.New("incomplete MCP task checkpoint")
	}
	return checkpoint, nil
}

// TaskCheckpointScope identifies the owning Inbox request and MCP tool call
// shared by checkpoint lookups and appends so callers cannot transpose fields.
type TaskCheckpointScope struct {
	RoomID        string
	RequestID     string
	RootRequestID string
	AgentID       string
	ProjectID     string
	ToolName      string
	InvocationID  string
	Arguments     map[string]any
}

// FindTaskCheckpoint finds the single resumable or exact-match checkpoint.
func FindTaskCheckpoint(ctx context.Context, repository db.InboxRequestRepository, scope TaskCheckpointScope) (*TaskCandidate, error) {
	if repository == nil {
		return nil, nil
	}
	hash, err := ArgumentsHash(scope.AgentID, scope.ProjectID, scope.ToolName, scope.Arguments)
	if err != nil {
		return nil, err
	}
	requests, err := repository.ListInboxRequests(ctx, scope.RoomID)
	if err != nil {
		return nil, fmt.Errorf("read prior Inbox MCP task checkpoints: %w", err)
	}
	latest := make(map[string]TaskCandidate)
	order := make([]string, 0)
	for _, request := range requests {
		for _, step := range request.Steps {
			if step.Kind != TaskCheckpointKind {
				continue
			}
			checkpoint, openErr := OpenTaskCheckpoint(step.Text)
			if openErr != nil || checkpoint.AgentID != strings.TrimSpace(scope.AgentID) || checkpoint.ProjectID != strings.TrimSpace(scope.ProjectID) || checkpoint.ToolName != strings.TrimSpace(scope.ToolName) || checkpoint.ArgumentsHash != hash {
				continue
			}
			key := checkpoint.RootRequestID + "\x00" + checkpoint.InvocationID
			if _, ok := latest[key]; !ok {
				order = append(order, key)
			}
			latest[key] = TaskCandidate{RequestID: request.RequestID, State: request.State, Checkpoint: checkpoint}
		}
	}
	if strings.TrimSpace(scope.InvocationID) != "" {
		if exact, ok := latest[scope.RequestID+"\x00"+scope.InvocationID]; ok {
			exact.Exact = true
			return &exact, nil
		}
	}
	var candidates []TaskCandidate
	for _, key := range order {
		candidate := latest[key]
		if candidate.Checkpoint.Complete && !(candidate.State == "interrupted" && candidate.Checkpoint.Response != nil) {
			continue
		}
		if candidate.RequestID == scope.RequestID && candidate.State == "running" && candidate.Checkpoint.RootRequestID == scope.RequestID {
			continue
		}
		candidates = append(candidates, candidate)
	}
	if len(candidates) > 1 {
		return nil, errors.New("multiple unfinished provider tasks match this MCP call; reconcile the existing task before starting another")
	}
	if len(candidates) == 1 {
		return &candidates[0], nil
	}
	return nil, nil
}

// AppendTaskCheckpoint persists an encrypted MCP task checkpoint step.
func AppendTaskCheckpoint(store db.InboxLifecycleRepository, scope TaskCheckpointScope, update mcp.TaskCheckpoint) error {
	hash, err := ArgumentsHash(scope.AgentID, scope.ProjectID, scope.ToolName, scope.Arguments)
	if err != nil {
		return fmt.Errorf("hash MCP task arguments: %w", err)
	}
	checkpoint := TaskCheckpoint{
		RootRequestID:  strings.TrimSpace(scope.RootRequestID),
		AgentID:        strings.TrimSpace(scope.AgentID),
		ProjectID:      strings.TrimSpace(scope.ProjectID),
		ToolName:       strings.TrimSpace(scope.ToolName),
		ArgumentsHash:  hash,
		InvocationID:   strings.TrimSpace(scope.InvocationID),
		RequestState:   update.RequestState,
		InputResponses: update.InputResponses,
		Response:       update.Response,
		Complete:       update.Response != nil && strings.EqualFold(strings.TrimSpace(update.Response.ResultType), "complete"),
	}
	sealed, err := SealTaskCheckpoint(checkpoint)
	if err != nil {
		return fmt.Errorf("encrypt MCP task checkpoint: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	state, err := store.GetInboxRequestState(ctx, scope.RoomID, scope.RequestID)
	if err != nil {
		return fmt.Errorf("verify owning Inbox request before saving MCP task: %w", err)
	}
	if state != "running" && state != "queued" {
		return fmt.Errorf("owning Inbox request is %s; MCP task checkpoint was not saved", state)
	}
	if err := store.AppendInboxStep(ctx, scope.RoomID, scope.RequestID, TaskCheckpointKind, sealed); err != nil {
		return fmt.Errorf("save MCP task checkpoint: %w", err)
	}
	return nil
}

// SameInputResponses compares two JSON-serializable input response maps.
func SameInputResponses(left, right map[string]any) bool {
	leftRaw, leftErr := json.Marshal(left)
	rightRaw, rightErr := json.Marshal(right)
	return leftErr == nil && rightErr == nil && bytes.Equal(leftRaw, rightRaw)
}
