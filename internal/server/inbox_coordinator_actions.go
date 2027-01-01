package server

import (
	"context"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/server/inboxbrain"
	"github.com/buchin/cuan/internal/server/inboxproject"
	"github.com/buchin/cuan/internal/server/inboxteam"
)

type (
	inboxTeamAction    = inboxteam.Action
	inboxBrainAction   = inboxbrain.Action
	inboxProjectAction = inboxproject.Action
)

func parseInboxTeam(content string) (string, *inboxTeamAction, error) {
	return inboxteam.Parse(content)
}

func (s *Server) applyInboxTeam(ctx context.Context, q db.InboxRequest, content string) string {
	return inboxteam.Apply(s.authSvc, ctx, q, content)
}

func parseInboxBrain(content string) (string, *inboxBrainAction, error) {
	return inboxbrain.Parse(content)
}

func (s *Server) applyInboxBrain(ctx context.Context, q db.InboxRequest, content string) string {
	return inboxbrain.Apply(inboxbrain.Deps{
		Store:         s.AIProviderStore(),
		BinaryManager: s.BinaryManager(),
		Registry:      s.ProviderRegistry(),
	}, ctx, q, content)
}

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
