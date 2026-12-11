package server

import (
	"context"

	"github.com/buchin/cuan/internal/db"
)

// Historical persona IDs are routing aliases for the editable public assistant.
// Keep their saved task/request IDs intact, but never pin old Inbox work to a
// retired persona's provider connection when the public assistant exists.
// The alias table lives in db.ResolveAgentAlias (single canonical source).
func (s *Server) runtimeAgent(ctx context.Context, id string) (*db.Agent, error) {
	if db.ResolveAgentAlias(id) == db.AgentIDCuan {
		if current, err := s.agentRepo.GetAgentByID(ctx, db.AgentIDCuan); err == nil && current != nil {
			return current, nil
		}
	}
	return s.agentRepo.GetAgentByID(ctx, id)
}

func (s *Server) sameRuntimeAgent(ctx context.Context, left, right string) bool {
	if left == "" || right == "" {
		return false
	}
	if left == right {
		return true
	}
	if s.agentRepo == nil {
		return false
	}
	a, err := s.runtimeAgent(ctx, left)
	if err != nil || a == nil {
		return false
	}
	b, err := s.runtimeAgent(ctx, right)
	return err == nil && b != nil && a.ID == b.ID
}
