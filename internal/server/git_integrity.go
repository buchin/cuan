package server

import (
	"context"

	"github.com/buchin/cuan/internal/server/gitintegrity"
)

type GitIntegrityReport = gitintegrity.Report

func inspectGitIntegrity(ctx context.Context, dir string, liveReleaseSHA string) GitIntegrityReport {
	return gitintegrity.Inspect(ctx, dir, liveReleaseSHA)
}

func fetchAndInspectUpstream(ctx context.Context, dir string, liveReleaseSHA string) GitIntegrityReport {
	return gitintegrity.FetchAndInspect(ctx, dir, liveReleaseSHA)
}
