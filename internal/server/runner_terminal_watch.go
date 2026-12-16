package server

import (
	"context"
	"crypto/subtle"
	"net/http"
	"time"

	"github.com/buchin/cuan/internal/task"
	"github.com/go-chi/chi/v5"
)

func (s *Server) remoteTerminalAttempt(projectID string, attempt *task.TaskAttempt) bool {
	return attempt != nil && projectID != "" && projectID == s.cfg.PreferredCodeProjectID &&
		s.isExternalCodeRunner(attempt.RunnerID) && attempt.Status == task.AttemptStatusRunning &&
		!attempt.CancelRequested && attempt.CanceledAt == nil &&
		attempt.LeaseExpiresAt != nil && attempt.LeaseExpiresAt.After(time.Now())
}

func (s *Server) handleRunnerTerminalWatch(w http.ResponseWriter, r *http.Request) {
	token := r.Header.Get("X-Runner-Token")
	runnerID := r.URL.Query().Get("runner_id")
	if s.cfg.RunnerToken == "" || subtle.ConstantTimeCompare([]byte(token), []byte(s.cfg.RunnerToken)) != 1 ||
		!s.isExternalCodeRunner(runnerID) || s.cfg.PreferredCodeProjectID == "" {
		respondJSONError(w, http.StatusForbidden, "Remote terminal watch is not available for this runner")
		return
	}
	taskID, attemptID := r.URL.Query().Get("task_id"), chi.URLParam(r, "id")
	active := func(ctx context.Context) bool {
		ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		item, err := s.taskSvc.Store().GetTask(ctx, taskID)
		if err != nil || item == nil {
			return false
		}
		attempt, err := s.taskSvc.Store().GetLatestAttempt(ctx, taskID)
		return err == nil && s.remoteTerminalAttempt(item.ProjectID, attempt) &&
			attempt.ID == attemptID && attempt.RunnerID == runnerID
	}
	if s.taskSvc == nil || !active(r.Context()) {
		respondJSONError(w, http.StatusConflict, "Attempt is not active for this runner")
		return
	}
	s.remoteTerminalWatch.AcceptRunner(w, r, attemptID, active)
}
