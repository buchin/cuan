package runner

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

var ErrRunnerClaimLocked = errors.New("runner is claiming work or changing state")

func runnerClaimLockKey(id string) string {
	return "cuan-runner-claim:" + id
}

// UpdateClaimPause serializes an external lifecycle action with task claims.
// Hold the lock through submission to the provider so a runner cannot claim
// work between the idle check and an accepted suspension.
func (s *DBStore) UpdateClaimPause(ctx context.Context, id string, action func(paused, busy bool) (bool, error)) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var locked bool
	if err := tx.QueryRowContext(ctx, `SELECT pg_try_advisory_xact_lock(hashtextextended($1, 0))`, runnerClaimLockKey(id)).Scan(&locked); err != nil {
		return err
	}
	if !locked {
		return ErrRunnerClaimLocked
	}
	var paused, busy bool
	err = tx.QueryRowContext(ctx, `
		SELECT claims_paused, EXISTS (
			SELECT 1 FROM task_attempts WHERE runner_id = $1 AND status = 'running'
		) FROM runners WHERE id = $1`, id).Scan(&paused, &busy)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrRunnerNotFound
	}
	if err != nil {
		return err
	}
	next, actionErr := action(paused, busy)
	if next != paused {
		if _, err := tx.ExecContext(ctx, `UPDATE runners SET claims_paused = $2 WHERE id = $1`, id, next); err != nil {
			return fmt.Errorf("save runner claim state: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return actionErr
}
