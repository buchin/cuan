package server

import (
	"crypto/subtle"
	"net/http"
	"os"
	"time"

	"github.com/buchin/cuan/internal/git"
	"github.com/buchin/cuan/internal/task"
	"github.com/go-chi/chi/v5"
)

func (s *Server) handleRunnerVerificationSource(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := r.URL.Query().Get("runner_id")
	token := r.Header.Get("X-Runner-Token")
	if s.cfg.RunnerToken == "" || subtle.ConstantTimeCompare([]byte(token), []byte(s.cfg.RunnerToken)) != 1 ||
		!s.isExternalCodeRunner(id) || s.cfg.PreferredCodeProjectID == "" {
		respondJSONError(w, http.StatusForbidden, "Runner source transfer is not configured")
		return
	}
	detail, err := s.taskSvc.GetTaskDetail(ctx, r.URL.Query().Get("task_id"))
	if err != nil || detail == nil || detail.LatestAttempt == nil {
		respondJSONError(w, http.StatusNotFound, "Active attempt not found")
		return
	}
	if detail.ProjectID != s.cfg.PreferredCodeProjectID {
		respondJSONError(w, http.StatusForbidden, "Project is not configured for runner source transfer")
		return
	}
	attempt := detail.LatestAttempt
	if attempt.ID != chi.URLParam(r, "id") || attempt.RunnerID != id ||
		attempt.Status != task.AttemptStatusRunning || attempt.CancelRequested ||
		attempt.LeaseExpiresAt == nil || !attempt.LeaseExpiresAt.After(time.Now()) {
		respondJSONError(w, http.StatusConflict, "Attempt is not active for this runner")
		return
	}
	intent, err := task.ValidateVerificationSource(ctx, s.taskSvc.Store(), &detail.Task, attempt.ID)
	if err != nil || intent == nil || !intent.IsolatedWorkspace || intent.FinalizeAttemptID != "" {
		respondJSONError(w, http.StatusForbidden, "Attempt has no transferable verification source")
		return
	}
	snapshot, err := s.projectSvc.VerificationSnapshot(ctx, detail.ProjectID, detail.ID, intent.SourceCommit, intent.SourceCommit)
	if err != nil {
		respondJSONError(w, http.StatusServiceUnavailable, "Approved verification source is unavailable")
		return
	}
	file, err := os.CreateTemp("", "cuan-verification-*.bundle")
	if err != nil {
		respondJSONError(w, http.StatusServiceUnavailable, "Verification transfer storage is unavailable")
		return
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if err := git.NewClient().WriteVerificationBundle(ctx, snapshot, intent.SourceCommit, file); err != nil {
		respondJSONError(w, http.StatusServiceUnavailable, "Could not package the approved verification source")
		return
	}
	// A long transfer preparation must not outlive ownership of the attempt.
	current, err := s.taskSvc.Store().GetAttempt(ctx, attempt.ID)
	if err != nil || current == nil || current.Status != task.AttemptStatusRunning || current.RunnerID != id ||
		current.CancelRequested || current.LeaseExpiresAt == nil || !current.LeaseExpiresAt.After(time.Now()) {
		respondJSONError(w, http.StatusConflict, "Attempt is no longer active for this runner")
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Content-Type", "application/x-git-bundle")
	http.ServeContent(w, r, "verification.bundle", time.Time{}, file)
}
