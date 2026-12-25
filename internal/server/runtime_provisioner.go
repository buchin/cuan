package server

import (
	"context"

	"github.com/buchin/cuan/internal/server/runtimeprov"
)

func isIsolatedTestEnv() bool                      { return runtimeprov.IsIsolatedTestEnv() }
func ensureCandidateInPath(dir string)             { runtimeprov.EnsureCandidateInPath(dir) }
func findCandidateSandbox() string                 { return runtimeprov.FindCandidateSandbox() }
func findCandidateCLI(name string) string          { return runtimeprov.FindCandidateCLI(name) }
func EnsureRuntimePrerequisites(ctx context.Context) { runtimeprov.EnsureRuntimePrerequisites(ctx) }
