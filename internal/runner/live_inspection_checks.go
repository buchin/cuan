package runner

import (
	"context"
	"errors"

	"github.com/buchin/cuan/internal/executionpolicy"
	"github.com/buchin/cuan/internal/task"
)

// A failed check may itself change files. Observe the repository after checks
// on both paths; retaining a pre-check observation would misstate final scope.
func (req projectVerificationRequest) verifyLiveInspection(ctx context.Context) (verificationResult, *RepositoryVerification) {
	if !req.Policy.ReadOnlyRepository || req.Baseline == "" {
		return verificationResult{Error: "Live inspection requires a bound read-only repository baseline"}, nil
	}
	checks := runRegisteredProjectVerification(ctx, req.Root, req.Targets, req.BaseCommit)
	boundary, evidence := (projectVerificationRequest{
		Root:     req.Root,
		Policy:   req.Policy,
		Baseline: req.Baseline,
	}).verify(ctx)
	result := checks
	if !checks.Passed || !task.PassingProjectCheckSummary(checks.Summary) {
		result.Passed = false
		result.Error = "Live result inspection project checks did not pass"
		if checks.Error == "Project verification timed out after 5 minutes" {
			result.Error = task.InspectionProjectVerificationTimeout
		}
	}
	if !boundary.Passed {
		result.Passed = false
		result.Error = boundary.Error
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		result.Passed = false
		result.Error = task.InspectionProjectVerificationDeadline
	}
	return result, evidence
}

func verifyLiveInspectionChecks(ctx context.Context, root, targets string, policy executionpolicy.PublicationPolicy, baseline string, defaultBranch ...string) (verificationResult, *RepositoryVerification) {
	base := ""
	if len(defaultBranch) > 0 {
		base = defaultBranch[0]
	}
	return (projectVerificationRequest{
		Root:       root,
		BaseCommit: base,
		Targets:    targets,
		Policy:     policy,
		Baseline:   baseline,
	}).verifyLiveInspection(ctx)
}
