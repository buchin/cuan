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
type inboxMCPTaskCheckpointScope = inboxmcp.TaskCheckpointScope

func inboxMCPTaskArgumentsHash(agentID, projectID, toolName string, arguments map[string]any) (string, error) {
	return inboxmcp.ArgumentsHash(agentID, projectID, toolName, arguments)
}

func findInboxMCPTaskCheckpoint(ctx context.Context, repository db.InboxRequestRepository, scope inboxMCPTaskCheckpointScope) (*inboxmcp.TaskCandidate, error) {
	return inboxmcp.FindTaskCheckpoint(ctx, repository, scope)
}

func appendInboxMCPTaskCheckpoint(store db.InboxLifecycleRepository, scope inboxMCPTaskCheckpointScope, update mcp.TaskCheckpoint) error {
	return inboxmcp.AppendTaskCheckpoint(store, scope, update)
}

func sameMCPInputResponses(left, right map[string]any) bool {
	return inboxmcp.SameInputResponses(left, right)
}
