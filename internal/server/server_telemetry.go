package server

import (
	"context"

	"github.com/buchin/cuan/internal/server/telemetry"
)

type ServerTelemetry = telemetry.Snapshot

func (s *Server) getServerTelemetry(ctx context.Context, checkPath string) ServerTelemetry {
	if s == nil {
		return telemetry.Collect(ctx, nil, checkPath)
	}
	return telemetry.Collect(ctx, s.db, checkPath)
}

func getSystemResources(checkPath string) ServerTelemetry {
	return telemetry.GetSystemResources(checkPath)
}

func formatBytes(bytes uint64) string {
	return telemetry.FormatBytes(bytes)
}

