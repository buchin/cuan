package server

import (
	"context"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/mcp"
	"github.com/buchin/cuan/internal/server/inboxmcp"
)

const (
	inboxMCPTaskCheckpointKind   = inboxmcp.TaskCheckpointKind
	inboxMCPTaskCheckpointPrefix = inboxmcp.TaskCheckpointPrefix
)

type inboxMCPTaskCheckpoint = inboxmcp.TaskCheckpoint

func inboxMCPTaskArgumentsHash(agentID, projectID, toolName string, arguments map[string]any) (string, error) {
	return inboxmcp.ArgumentsHash(agentID, projectID, toolName, arguments)
}

func findInboxMCPTaskCheckpoint(ctx context.Context, repository db.InboxRequestRepository, roomID, requestID, agentID, projectID, toolName, invocationID string, arguments map[string]any) (*inboxmcp.TaskCandidate, error) {
	return inboxmcp.FindTaskCheckpoint(ctx, repository, roomID, requestID, agentID, projectID, toolName, invocationID, arguments)
}

func appendInboxMCPTaskCheckpoint(store db.InboxLifecycleRepository, roomID, requestID, rootRequestID, agentID, projectID, toolName, invocationID string, arguments map[string]any, update mcp.TaskCheckpoint) error {
	return inboxmcp.AppendTaskCheckpoint(store, roomID, requestID, rootRequestID, agentID, projectID, toolName, invocationID, arguments, update)
}

func sameMCPInputResponses(left, right map[string]any) bool {
	return inboxmcp.SameInputResponses(left, right)
}
