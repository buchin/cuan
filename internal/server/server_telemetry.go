package server

import (
	"context"

	"github.com/buchin/cuan/internal/server/telemetry"
)

type ServerTelemetry = telemetry.Snapshot

func classifyServerDiskCapacity(usedPercent float64, freeBytes uint64) (warning, critical bool) {
	return telemetry.ClassifyDiskCapacity(usedPercent, freeBytes)
}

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

func formatUptime(seconds uint64) string {
	return telemetry.FormatUptime(seconds)
}
