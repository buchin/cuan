package task

import (
	"context"
	"encoding/json"
	"strings"
	"time"
)

// VerificationIdentityStore restores only the exact source commit a completed
// verification attempt was bound to. It never supplies a review verdict,
// deployment receipt, or execution.
type VerificationIdentityStore interface {
	RestoreVerificationIdentity(context.Context, *Task, *TaskAttempt, *VerificationIntent, *TaskActivity) (bool, error)
}

// ReconcileVerificationIdentity repairs the applied-overwrite variant of the
// historical identity bug: One-Click Apply merged the verified branch and
// recorded the merge commit in task.CommitSHA, replacing the exact source
// commit the read-only verifier was bound to (production:
// msg_be911c00... verified aa9825f2, auto-apply overwrote it with the merge
// commit 19065fa2, the native source receipt stopped validating, and the
// task parked blocked behind contradicting reviews despite a saved PASS).
// The applied merge stays recorded in the completion note; only the source
// identity the verifier proof binds is restored.
func (s *Service) ReconcileVerificationIdentity(ctx context.Context, id string) (bool, error) {
	s.attemptMu.Lock()
	defer s.attemptMu.Unlock()
	s.taskMu.Lock()
	defer s.taskMu.Unlock()
	writer, ok := s.store.(VerificationIdentityStore)
	if !ok {
		return false, nil
	}
	t, err := s.store.GetTask(ctx, id)
	if err != nil {
		return false, err
	}
	a, err := s.store.GetLatestAttempt(ctx, id)
	if err != nil {
		return false, err
	}
	if t.Status != TaskStatusBlocked || a == nil || a.FinishedAt == nil || a.CancelRequested || a.CanceledAt != nil {
		return false, nil
	}
	proof, err := VerificationIntentForAttempt(ctx, s.store, t, a.ID)
	if err != nil {
		return false, err
	}
	if proof == nil || proof.SourceAttemptID == "" || proof.SourceAttemptID == a.ID || !fullObjectID(proof.SourceCommit) {
		return false, nil
	}
	if t.CommitSHA == proof.SourceCommit || !fullObjectID(t.CommitSHA) {
		return false, nil
	}
	// Only the recorded One-Click Apply overwrite is restored. Any other
	// divergence keeps the current identity and fails closed.
	if !strings.Contains(t.CompleteNote, "Perubahan telah berhasil diterapkan (Commit "+t.CommitSHA+")") {
		return false, nil
	}
	restored := *t
	restored.CommitSHA = proof.SourceCommit
	if _, err := ValidateVerificationSource(ctx, s.store, &restored, a.ID); err != nil {
		return false, nil
	}
	events, err := s.store.ListActivities(ctx, id)
	if err != nil {
		return false, err
	}
	receipt := false
	for _, e := range events {
		if e != nil && e.TaskID == id && e.AttemptID != nil && *e.AttemptID == a.ID && e.Author == a.RunnerID && e.ActivityType == "verification_source_verified" && e.Message == proof.SourceCommit {
			receipt = true
			break
		}
	}
	if !receipt {
		return false, nil
	}
	raw, _ := json.Marshal(map[string]string{"source_attempt_id": proof.SourceAttemptID, "verification_attempt_id": a.ID, "previous_commit": t.CommitSHA, "restored_source_commit": proof.SourceCommit, "reason": "Restore exact source commit bound by the immutable verification intent and native source receipt; the applied merge commit remains recorded in the completion note."})
	activity := &TaskActivity{ID: "verification-identity:" + a.ID, TaskID: id, AttemptID: &a.ID, ActivityType: "verification_identity_reconciled", Author: "system", Message: string(raw), CreatedAt: time.Now().UTC()}
	return writer.RestoreVerificationIdentity(ctx, t, a, proof, activity)
}

func (s *DBStore) RestoreVerificationIdentity(ctx context.Context, t *Task, a *TaskAttempt, proof *VerificationIntent, activity *TaskActivity) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "task:"+t.ID); err != nil {
		return false, err
	}
	if _, err = tx.ExecContext(ctx, `SELECT id FROM tasks WHERE id=$1 FOR UPDATE`, t.ID); err != nil {
		return false, err
	}
	result, err := tx.ExecContext(ctx, `UPDATE tasks t SET commit_sha=$4,updated_at=NOW()
	WHERE t.id=$1 AND t.status='blocked' AND t.updated_at=$2 AND t.commit_sha=$3
	AND (SELECT id FROM task_attempts WHERE task_id=t.id ORDER BY attempt_number DESC,created_at DESC,id DESC LIMIT 1)=$5
	AND EXISTS(SELECT 1 FROM task_attempts WHERE id=$5 AND task_id=t.id AND status IN ('succeeded','failed','interrupted') AND finished_at IS NOT NULL AND NOT COALESCE(cancel_requested,false) AND canceled_at IS NULL)
	AND EXISTS(SELECT 1 FROM task_attempts WHERE id=$6 AND task_id=t.id AND status IN ('failed','succeeded') AND NOT COALESCE(cancel_requested,false) AND canceled_at IS NULL)
	AND NOT EXISTS(SELECT 1 FROM task_attempts WHERE task_id=t.id AND status IN ('queued','running'))
	AND NOT EXISTS(SELECT 1 FROM task_launches WHERE task_id=t.id AND state IN ('queued','claimed','started'))`, t.ID, t.UpdatedAt, t.CommitSHA, proof.SourceCommit, a.ID, proof.SourceAttemptID)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	if err != nil || n == 0 {
		return false, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO task_activities(id,task_id,attempt_id,activity_type,author,message,created_at) VALUES($1,$2,$3,$4,$5,$6,$7)`, activity.ID, activity.TaskID, activity.AttemptID, activity.ActivityType, activity.Author, activity.Message, activity.CreatedAt); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

func (m *MemoryStore) RestoreVerificationIdentity(_ context.Context, t *Task, a *TaskAttempt, proof *VerificationIntent, activity *TaskActivity) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	current := m.tasks[t.ID]
	attempt := m.attempts[a.ID]
	statusOK := attempt != nil && (attempt.Status == AttemptStatusSucceeded || attempt.Status == AttemptStatusFailed || attempt.Status == AttemptStatusInterrupted)
	if current == nil || !statusOK || current.Status != TaskStatusBlocked || !current.UpdatedAt.Equal(t.UpdatedAt) || current.CommitSHA != t.CommitSHA || attempt.FinishedAt == nil || attempt.CancelRequested || attempt.CanceledAt != nil {
		return false, nil
	}
	source := m.attempts[proof.SourceAttemptID]
	if source == nil || source.TaskID != t.ID || (source.Status != AttemptStatusFailed && source.Status != AttemptStatusSucceeded) || source.CancelRequested || source.CanceledAt != nil {
		return false, nil
	}
	for _, candidate := range m.attempts {
		if candidate.TaskID == t.ID && (candidate.Status == AttemptStatusRunning || candidate.Status == AttemptStatusQueued || candidate.AttemptNumber > a.AttemptNumber || (candidate.AttemptNumber == a.AttemptNumber && (candidate.CreatedAt.After(a.CreatedAt) || candidate.CreatedAt.Equal(a.CreatedAt) && candidate.ID > a.ID))) {
			return false, nil
		}
	}
	for _, launch := range m.launches {
		if launch.TaskID == t.ID && (launch.State == "queued" || launch.State == "claimed" || launch.State == "started") {
			return false, nil
		}
	}
	copyTask := *current
	copyTask.CommitSHA = proof.SourceCommit
	copyTask.UpdatedAt = time.Now().UTC()
	m.tasks[t.ID] = &copyTask
	copyActivity := *activity
	m.activities[activity.ID] = &copyActivity
	return true, nil
}
