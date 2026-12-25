package server

import (
	"context"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/server/inboxproject"
)

type inboxProjectAction = inboxproject.Action

func parseInboxProject(content string) (string, *inboxProjectAction, error) {
	return inboxproject.Parse(content)
}

func (s *Server) applyInboxProject(ctx context.Context, q db.InboxRequest, content string) string {
	return inboxproject.Apply(s.projectSvc, ctx, q, content)
}

func parseEnvLines(raw string) map[string]string {
	return inboxproject.ParseEnvLines(raw)
}

func serializeEnvLines(env map[string]string) string {
	return inboxproject.SerializeEnvLines(env)
}
