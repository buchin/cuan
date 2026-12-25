package server

import (
	"context"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/server/inboxbrain"
)

type inboxBrainAction = inboxbrain.Action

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
