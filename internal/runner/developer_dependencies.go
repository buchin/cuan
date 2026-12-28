package runner

import (
	"github.com/buchin/cuan/internal/executionpolicy"
	"github.com/buchin/cuan/internal/task"
)

func hasFrontendVerificationScopeForClaim(claim *ClaimTaskResponse) bool {
	if claim == nil {
		return false
	}
	if claim.VisualRecipe != nil || len(claim.VisualChangedFiles) > 0 {
		return true
	}
	if claim.Task != nil {
		if executionpolicy.HasVisualScope(claim.Task.Title) || executionpolicy.HasVisualScope(claim.Task.Instructions) {
			return true
		}
		for _, item := range claim.Task.DoDChecklist {
			if executionpolicy.HasVisualScope(item.Text) {
				return true
			}
		}
	}
	return false
}

// claimNeedsFrontendDependencies is the single predicate shared across
// developer, read-only audit, and isolated verifier lanes so every frontend
// task gets locked node_modules from the runner's warm cache even when
// RequiresVision is false (e.g. text-only UI/CSV/layout feature prompts).
func claimNeedsFrontendDependencies(claim *ClaimTaskResponse) bool {
	return claim != nil && (claim.RequiresVision || hasFrontendVerificationScopeForClaim(claim))
}

// Prepare frontend tooling only for visual/frontend development in an isolated
// code workspace. Inspectors, operational jobs and ordinary backend work retain
// their existing preparation paths and execution permissions.
func developerFrontendDependenciesRequired(claim *ClaimTaskResponse, isolated bool) bool {
	return isolated && claim != nil && claim.Task != nil && claimNeedsFrontendDependencies(claim) &&
		task.NormalizeExecutionCategory(claim.Task.ExecutionCategory) == task.ExecutionCategoryCode &&
		!claim.PublicationLimits.ReadOnlyRepository && claim.Verification == nil &&
		claim.LiveInspection == nil && claim.NativeRelease == nil
}

// readOnlyFrontendDependenciesRequired reports whether a standalone read-only
// operational/audit snapshot (without Verification, LiveInspection, or
// NativeRelease intents) needs locked frontend dependencies prepared from the
// runner's warm cache before the read-only baseline is recorded.
func readOnlyFrontendDependenciesRequired(claim *ClaimTaskResponse, lane string) bool {
	if claim == nil || claim.Task == nil || lane == task.ExecutionCategoryCode {
		return false
	}
	if claim.Verification != nil || claim.LiveInspection != nil || claim.NativeRelease != nil {
		return false
	}
	policy := executionpolicy.FromInstructions(claim.Task.Instructions).Restrict(claim.PublicationLimits)
	if !policy.ReadOnlyRepository {
		return false
	}
	return claimNeedsFrontendDependencies(claim)
}

// verificationFrontendDependenciesRequired determines whether an isolated source
// verifier needs frontend dependencies. Pure backend tasks skip node_modules seeding,
// while tasks with vision requirements, registered visual recipes, or frontend scope
// retain complete dependencies per manifest and lockfile even when UI modification is prohibited.
// Optional visual verification scripts in the repository (such as scripts/verify-ui.sh)
// that are not bound to the claim do not trigger frontend dependencies for pure backend tasks.
func verificationFrontendDependenciesRequired(claim *ClaimTaskResponse, _ string) bool {
	if claim == nil || claim.Verification == nil {
		return false
	}
	return claimNeedsFrontendDependencies(claim)
}
