package server

import (
	"context"
	"io"

	"github.com/buchin/cuan/internal/server/deploycheckout"
)

func prepareIsolatedDeploymentCheckout(ctx context.Context, source, projectID, branch, commit string, log io.Writer, gitEnv []string) (string, string, error) {
	return deploycheckout.Prepare(ctx, source, projectID, branch, commit, log, gitEnv, redactGitCredentials)
}

