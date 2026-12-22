package server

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

const inboxMCPTaskCheckpointKind = "mcp_task_checkpoint"

const inboxMCPTaskCheckpointPrefix = "cuan-mcp-task-checkpoint:v1:"

const inboxMCPTaskCheckpointMaxBytes = 64 * 1024

type inboxMCPTaskCheckpoint struct {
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

type inboxMCPTaskCandidate struct {
	requestID  string
	state      string
	exact      bool
	checkpoint inboxMCPTaskCheckpoint
}

func inboxMCPTaskArgumentsHash(agentID, projectID, toolName string, arguments map[string]any) (string, error) {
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

func sealInboxMCPTaskCheckpoint(checkpoint inboxMCPTaskCheckpoint) (string, error) {
	if strings.TrimSpace(checkpoint.RootRequestID) == "" || strings.TrimSpace(checkpoint.ToolName) == "" || strings.TrimSpace(checkpoint.ArgumentsHash) == "" || strings.TrimSpace(checkpoint.RequestState) == "" {
		return "", errors.New("MCP task checkpoint is incomplete")
	}
	raw, err := json.Marshal(checkpoint)
	if err != nil {
		return "", err
	}
	if len(raw) > inboxMCPTaskCheckpointMaxBytes {
		return "", fmt.Errorf("MCP task checkpoint exceeds %d bytes", inboxMCPTaskCheckpointMaxBytes)
	}
	sealed, err := agent.EncryptCredential(string(raw))
	if err != nil {
		return "", err
	}
	return inboxMCPTaskCheckpointPrefix + sealed, nil
}

func openInboxMCPTaskCheckpoint(raw string) (inboxMCPTaskCheckpoint, error) {
	if !strings.HasPrefix(raw, inboxMCPTaskCheckpointPrefix) {
		return inboxMCPTaskCheckpoint{}, errors.New("invalid MCP task checkpoint")
	}
	plain, err := agent.DecryptCredential(strings.TrimPrefix(raw, inboxMCPTaskCheckpointPrefix))
	if err != nil {
		return inboxMCPTaskCheckpoint{}, err
	}
	var checkpoint inboxMCPTaskCheckpoint
	if err := json.Unmarshal([]byte(plain), &checkpoint); err != nil {
		return inboxMCPTaskCheckpoint{}, err
	}
	if strings.TrimSpace(checkpoint.RootRequestID) == "" || strings.TrimSpace(checkpoint.ToolName) == "" || strings.TrimSpace(checkpoint.ArgumentsHash) == "" || strings.TrimSpace(checkpoint.RequestState) == "" {
		return inboxMCPTaskCheckpoint{}, errors.New("incomplete MCP task checkpoint")
	}
	return checkpoint, nil
}

func findInboxMCPTaskCheckpoint(ctx context.Context, repository db.InboxRequestRepository, roomID, requestID, agentID, projectID, toolName, invocationID string, arguments map[string]any) (*inboxMCPTaskCandidate, error) {
	if repository == nil {
		return nil, nil
	}
	argumentsHash, err := inboxMCPTaskArgumentsHash(agentID, projectID, toolName, arguments)
	if err != nil {
		return nil, err
	}
	requests, err := repository.ListInboxRequests(ctx, roomID)
	if err != nil {
		return nil, fmt.Errorf("read prior Inbox MCP task checkpoints: %w", err)
	}
	latest := make(map[string]inboxMCPTaskCandidate)
	order := make([]string, 0)
	for _, request := range requests {
		for _, step := range request.Steps {
			if step.Kind != inboxMCPTaskCheckpointKind {
				continue
			}
			checkpoint, openErr := openInboxMCPTaskCheckpoint(step.Text)
			if openErr != nil || checkpoint.AgentID != strings.TrimSpace(agentID) || checkpoint.ProjectID != strings.TrimSpace(projectID) || checkpoint.ToolName != strings.TrimSpace(toolName) || checkpoint.ArgumentsHash != argumentsHash {
				continue
			}
			key := checkpoint.RootRequestID + "\x00" + checkpoint.InvocationID
			if _, ok := latest[key]; !ok {
				order = append(order, key)
			}
			latest[key] = inboxMCPTaskCandidate{requestID: request.RequestID, state: request.State, checkpoint: checkpoint}
		}
	}
	if strings.TrimSpace(invocationID) != "" {
		if exact, ok := latest[requestID+"\x00"+invocationID]; ok {
			exact.exact = true
			return &exact, nil
		}
	}
	var candidates []inboxMCPTaskCandidate
	for _, key := range order {
		candidate := latest[key]
		if candidate.checkpoint.Complete && !(candidate.state == "interrupted" && candidate.checkpoint.Response != nil) {
			continue
		}
		// A different tool call in the same live turn may intentionally start
		// another task. Reuse by arguments only after that request was interrupted
		// or when recovering from a previous Inbox turn.
		if candidate.requestID == requestID && candidate.state == "running" && candidate.checkpoint.RootRequestID == requestID {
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

func appendInboxMCPTaskCheckpoint(store db.InboxLifecycleRepository, roomID, requestID, rootRequestID, agentID, projectID, toolName, invocationID string, arguments map[string]any, update mcp.TaskCheckpoint) error {
	argumentsHash, err := inboxMCPTaskArgumentsHash(agentID, projectID, toolName, arguments)
	if err != nil {
		return fmt.Errorf("hash MCP task arguments: %w", err)
	}
	checkpoint := inboxMCPTaskCheckpoint{
		RootRequestID:  strings.TrimSpace(rootRequestID),
		AgentID:        strings.TrimSpace(agentID),
		ProjectID:      strings.TrimSpace(projectID),
		ToolName:       strings.TrimSpace(toolName),
		ArgumentsHash:  argumentsHash,
		InvocationID:   strings.TrimSpace(invocationID),
		RequestState:   update.RequestState,
		InputResponses: update.InputResponses,
		Response:       update.Response,
		Complete:       update.Response != nil && strings.EqualFold(strings.TrimSpace(update.Response.ResultType), "complete"),
	}
	sealed, err := sealInboxMCPTaskCheckpoint(checkpoint)
	if err != nil {
		return fmt.Errorf("encrypt MCP task checkpoint: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	state, err := store.GetInboxRequestState(ctx, roomID, requestID)
	if err != nil {
		return fmt.Errorf("verify owning Inbox request before saving MCP task: %w", err)
	}
	if state != "running" && state != "queued" {
		return fmt.Errorf("owning Inbox request is %s; MCP task checkpoint was not saved", state)
	}
	if err := store.AppendInboxStep(ctx, roomID, requestID, inboxMCPTaskCheckpointKind, sealed); err != nil {
		return fmt.Errorf("save MCP task checkpoint: %w", err)
	}
	return nil
}

func sameMCPInputResponses(left, right map[string]any) bool {
	leftRaw, leftErr := json.Marshal(left)
	rightRaw, rightErr := json.Marshal(right)
	return leftErr == nil && rightErr == nil && bytes.Equal(leftRaw, rightRaw)
}
