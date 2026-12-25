package server

import (
	"context"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/server/inboxteam"
)

type inboxTeamAction = inboxteam.Action

func parseInboxTeam(content string) (string, *inboxTeamAction, error) {
	return inboxteam.Parse(content)
}

func (s *Server) applyInboxTeam(ctx context.Context, q db.InboxRequest, content string) string {
	return inboxteam.Apply(s.authSvc, ctx, q, content)
}
