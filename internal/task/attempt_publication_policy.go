package task

import (
	"context"
	"github.com/buchin/cuan/internal/executionpolicy"
)

// Revision restrictions belong to the exact execution intent, not whichever
// launch happens to be newest by the time a runner reports completion.
type AttemptLaunchStore interface {
	LaunchForAttempt(context.Context, string) (*TaskLaunch, error)
}

func AttemptPublicationPolicy(ctx context.Context, store Store, t *Task, attemptID string) (executionpolicy.PublicationPolicy, error) {
	policy := ScopePublicationPolicy(t)
	if launches, ok := store.(AttemptLaunchStore); ok {
		launch, err := launches.LaunchForAttempt(ctx, attemptID)
		if err != nil {
			return policy, err
		}
		if launch != nil && launch.TaskID == t.ID {
			proof, err := VerificationIntentForLaunch(t, launch)
			if err != nil {
				return policy, err
			}
			policy = launchPublicationPolicy(t, launch, proof != nil)
		}
	}
	return policy, nil
}

func launchPublicationPolicy(t *Task, launch *TaskLaunch, verification bool) executionpolicy.PublicationPolicy {
	policy := ScopePublicationPolicy(t)
	// Revision carries execution feedback: coordinator corrections, verifier
	// findings and reviewer prose. Only the launch's recorded publication
	// authority may restrict publication; generated feedback must never revoke
	// an approved push/deploy scope. Rows written before provenance tracking
	// (NULL) fall back to Revision so existing owner-bound launches keep working.
	authority := launch.Revision
	if launch.PublicationAuthority != nil {
		authority = *launch.PublicationAuthority
	}
	revision := executionpolicy.FromInstructions(authority)
	if verification || launch.ReadOnly {
		revision.ReadOnlyRepository = true
		revision.DenyPush = true
		revision.DenyDeploy = true
	}
	return policy.Restrict(revision)
}
func (s *Service) AttemptPublicationPolicy(ctx context.Context, taskID, attemptID string) (executionpolicy.PublicationPolicy, error) {
	t, err := s.store.GetTask(ctx, taskID)
	if err != nil {
		return executionpolicy.PublicationPolicy{}, err
	}
	return AttemptPublicationPolicy(ctx, s.store, t, attemptID)
}
func (s *DBStore) LaunchForAttempt(ctx context.Context, attemptID string) (*TaskLaunch, error) {
	return scanLaunch(s.db.QueryRowContext(ctx, `SELECT `+launchColumns+` FROM task_launches WHERE attempt_id=$1`, attemptID))
}
func (m *MemoryStore) LaunchForAttempt(_ context.Context, attemptID string) (*TaskLaunch, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, j := range m.launches {
		if attemptRequestID(j.TaskID, j.RequestID) == attemptID {
			return copyLaunch(j), nil
		}
	}
	return nil, nil
}

// ScopePublicationPolicy restricts execution to original account-data work;
// repository existence and historical lane defaults grant no source publication.
func ScopePublicationPolicy(t *Task) executionpolicy.PublicationPolicy {
	policy := executionpolicy.FromInstructions(t.Instructions)
	if NormalizeExecutionCategory(t.ExecutionCategory) == ExecutionCategoryReadOnly || IsAccountOutcome(t) {
		policy = policy.Restrict(executionpolicy.PublicationPolicy{ReadOnlyRepository: true, DenyPush: true, DenyDeploy: true})
	}
	return policy
}
