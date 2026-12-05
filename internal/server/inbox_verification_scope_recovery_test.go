package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/runner"
	"github.com/buchin/cuan/internal/task"
)

const scopeAuditFailure = "Read-only scope verification failed: repository state changed or could not be verified. Preserve existing work; do not repair unrelated tests or publish changes."

// A read-only audit can fail after its agent already produced a complete report,
// only because the platform could not prove its own snapshot stayed unchanged.
// Re-running it immediately repeats the same platform defect; refusing forever
// strands an otherwise complete result. The honest contract is one re-run, and
// only after the runner offers a different audit capability.
func TestVerificationScopeAuditRecovery(t *testing.T) {
	for _, scenario := range []string{"legacy capability", "same capability", "changed capability"} {
		t.Run(scenario, func(t *testing.T) {
			verificationScopeAuditContract(t, scenario)
		})
	}
}

func verificationScopeAuditContract(t *testing.T, scenario string) {
	t.Helper()
	ctx := context.Background()
	s, d, q := stalledReviewFixture(t, "completed")
	verificationFollowupQueueContract(t, s, d, q)
	store := s.taskSvc.Store()
	_ = store.DeleteTask(ctx, "busy")
	_ = store.DeleteTask(ctx, "phase-blocker")
	d, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatalf("fixture setup failed: %v", err)
	}
	job, err := s.taskSvc.GetLaunch(ctx, task.LaunchID(d.ID, task.VerificationRequestID(d.ID, d.CommitSHA, d.LatestAttempt.ID)))
	if err != nil || job == nil {
		t.Fatal("missing scheduled verification", err)
	}
	claimed, err := store.(task.LaunchStore).ClaimLaunch(ctx, time.Now(), "scope-audit-original", job.ID)
	if err != nil {
		t.Fatalf("fixture setup failed: %v", err)
	}
	verifier, err := s.taskSvc.CreateAttempt(ctx, d.ID, "owner", task.CreateAttemptRequest{RunnerID: "verifier", AgentName: d.AssignedAgent, RequestID: job.RequestID, OwnerAuthorized: true})
	if err != nil {
		t.Fatalf("fixture setup failed: %v", err)
	}
	runnerStore := runner.NewMemoryStore(store)
	s.runnerSvc = runner.NewService(runnerStore, store, nil)
	s.runnerSvc.SetEventBus(runner.NewEventBus())
	if _, err := s.runnerSvc.Heartbeat(ctx, runner.HeartbeatRequest{RunnerID: "verifier"}, time.Minute); err != nil {
		t.Fatalf("fixture setup failed: %v", err)
	}
	if _, err := s.runnerSvc.Claim(ctx, runner.ClaimTaskRequest{RunnerID: "verifier"}, time.Minute); err != nil {
		t.Fatalf("fixture setup failed: %v", err)
	}
	// The failed verifier ran to completion (exit 0) and only its own audit
	// failed. The recorded capability is what a later recovery must compare.
	evidence := &runner.RepositoryVerification{Baseline: strings.Repeat("b", 64), Final: strings.Repeat("c", 64)}
	switch scenario {
	case "same capability":
		evidence.Policy = task.ScopeAuditPolicy
	case "changed capability":
		evidence.Policy = "readonly-scope-v1"
	}
	if _, err := s.runnerSvc.Complete(ctx, verifier.ID, runner.CompleteAttemptRequest{RunnerID: "verifier", Status: task.AttemptStatusFailed, ExitCode: 0, ErrorMessage: scopeAuditFailure, RepositoryVerification: evidence}); err != nil {
		t.Fatalf("fixture setup failed: %v", err)
	}
	if err := s.taskSvc.FinishLaunch(ctx, job.ID, claimed.LeaseToken, "stopped", time.Now().UTC(), ""); err != nil {
		t.Fatalf("fixture setup failed: %v", err)
	}
	d, err = s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatalf("fixture setup failed: %v", err)
	}
	if d.LatestAttempt.ID != verifier.ID || !task.ReadOnlyVerificationAttemptCompleted(d.LatestAttempt) {
		t.Fatalf("fixture is not a completed scope audit: %+v", d.LatestAttempt)
	}
	prior, err := task.VerificationIntentForAttempt(ctx, store, &d.Task, verifier.ID)
	if err != nil || prior == nil {
		t.Fatal("missing verifier intent", err)
	}
	var origin db.InboxRequest
	rows, _ := s.projectStudioRepo.(db.InboxRequestRepository).ListInboxRequests(ctx, d.SourceRoomID)
	for _, row := range rows {
		if row.MessageID == d.SourceMessageID {
			origin = row
		}
	}
	if origin.RequestID == "" {
		t.Fatal("missing source authorization")
	}
	if _, err := s.runnerSvc.Heartbeat(ctx, runner.HeartbeatRequest{RunnerID: "verifier", ScopeAudit: &task.ScopeAuditRuntime{Policy: task.ScopeAuditPolicy, CheckedAt: time.Now().UTC()}}, time.Minute); err != nil {
		t.Fatalf("fixture setup failed: %v", err)
	}
	// Readiness lives in the shared runner store, never in this API process.
	s.runnerSvc = runner.NewService(runnerStore, store, nil)
	s.runnerSvc.SetEventBus(runner.NewEventBus())
	// Keep the project lane busy so the durable recovery intent is observed in
	// its queued state instead of being claimed by this fixture immediately.
	if err := store.CreateTask(ctx, &task.Task{ID: "scope-audit-busy", ProjectID: d.ProjectID, Status: task.TaskStatusDoing, ExecutionCategory: task.ExecutionCategoryCode}); err != nil {
		t.Fatalf("fixture setup failed: %v", err)
	}
	recovers := scenario != "same capability"
	if got := s.recoverSourceVerifier(ctx, d, origin); got != recovers {
		t.Fatalf("recovery=%v scenario=%s", got, scenario)
	}
	if !recovers {
		// Never repeat the audit capability that already failed: no recovery
		// intent, no second attempt, no new budget.
		if _, err := s.taskSvc.GetLaunch(ctx, task.LaunchID(d.ID, task.VerificationRecoveryRequestID(d.ID, d.CommitSHA))); err == nil {
			t.Fatal("retried the audit capability that already failed")
		}
		return
	}
	for i := 0; i < 2; i++ {
		if !s.recoverSourceVerifier(ctx, d, origin) {
			t.Fatal("lost the idempotent pending recovery")
		}
	}
	queued, err := s.taskSvc.GetLaunch(ctx, task.LaunchID(d.ID, task.VerificationRecoveryRequestID(d.ID, d.CommitSHA)))
	if err != nil || queued == nil || queued.State != "queued" {
		t.Fatalf("missing queued scope recovery: %+v %v", queued, err)
	}
	proof, err := task.VerificationIntentForLaunch(&d.Task, queued)
	fingerprint := task.ScopeAuditFingerprint(task.ScopeAuditPolicy)
	if err != nil || proof == nil || proof.RecoveryCause != "scope_audit" || proof.RecoveryAttemptID != verifier.ID || proof.SourceAttemptID != prior.SourceAttemptID || proof.SourceCommit != d.CommitSHA || proof.ScopeAuditFingerprint != fingerprint || proof.RuntimeFingerprint != "" {
		t.Fatalf("recovery changed the source or the capability: %+v %v", proof, err)
	}
	current, _ := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err := task.ValidateVerificationScopeRecovery(ctx, store, &d.Task, proof, current.Activities); err != nil {
		t.Fatal("native scope admission receipt lost", err)
	}
	for _, fault := range []string{"agent receipt", "wrong capability", "wrong owner", "future receipt", "old receipt", "missing receipt"} {
		var events []*task.TaskActivity
		for _, event := range current.Activities {
			copied := *event
			if event.ActivityType == task.ActivityVerificationScopeRecovery {
				if fault == "missing receipt" {
					continue
				}
				var receipt task.VerificationScopeRecovery
				json.Unmarshal([]byte(event.Message), &receipt)
				switch fault {
				case "agent receipt":
					copied.Author = "agent"
				case "wrong capability":
					receipt.Fingerprint = task.ScopeAuditFingerprint("some-other-audit")
				case "wrong owner":
					receipt.OwnerID = "different"
				case "future receipt":
					receipt.CheckedAt = time.Now().Add(time.Hour)
				case "old receipt":
					receipt.CheckedAt = d.LatestAttempt.FinishedAt.Add(-time.Second)
				}
				raw, _ := json.Marshal(receipt)
				copied.Message = string(raw)
			}
			events = append(events, &copied)
		}
		if task.ValidateVerificationScopeRecovery(ctx, store, &d.Task, proof, events) == nil {
			t.Fatalf("invalid scope audit evidence accepted: %s", fault)
		}
	}
	// The recovery is itself a verifier; an identical second platform failure is
	// a new regression that needs a new capability, not an automatic chain.
	if err := store.DeleteTask(ctx, "scope-audit-busy"); err != nil {
		t.Fatalf("fixture setup failed: %v", err)
	}
	if _, err := store.(task.LaunchStore).ClaimLaunch(ctx, time.Now(), "scope-audit-recovery", queued.ID); err != nil {
		t.Fatalf("fixture setup failed: %v", err)
	}
	recovered, err := s.taskSvc.CreateAttempt(ctx, d.ID, "owner", task.CreateAttemptRequest{RunnerID: "verifier", AgentName: d.AssignedAgent, RequestID: queued.RequestID, OwnerAuthorized: true})
	if err != nil {
		t.Fatalf("fixture setup failed: %v", err)
	}
	if _, err := s.runnerSvc.Claim(ctx, runner.ClaimTaskRequest{RunnerID: "verifier"}, time.Minute); err != nil {
		t.Fatalf("fixture setup failed: %v", err)
	}
	if _, err := s.runnerSvc.Complete(ctx, recovered.ID, runner.CompleteAttemptRequest{RunnerID: "verifier", Status: task.AttemptStatusFailed, ExitCode: 0, ErrorMessage: scopeAuditFailure, RepositoryVerification: &runner.RepositoryVerification{Baseline: strings.Repeat("b", 64), Final: strings.Repeat("c", 64), Policy: task.ScopeAuditPolicy}}); err != nil {
		t.Fatalf("fixture setup failed: %v", err)
	}
	if err := s.taskSvc.FinishLaunch(ctx, queued.ID, "scope-audit-recovery", "stopped", time.Now().UTC(), ""); err != nil {
		t.Fatalf("fixture setup failed: %v", err)
	}
	current, _ = s.taskSvc.GetTaskDetail(ctx, d.ID)
	if current.LatestAttempt.ID != recovered.ID {
		t.Fatalf("recovery attempt not recorded: %+v", current.LatestAttempt)
	}
	if _, err := s.runnerSvc.Heartbeat(ctx, runner.HeartbeatRequest{RunnerID: "verifier", ScopeAudit: &task.ScopeAuditRuntime{Policy: task.ScopeAuditPolicy, CheckedAt: time.Now().UTC()}}, time.Minute); err != nil {
		t.Fatalf("fixture setup failed: %v", err)
	}
	if s.recoverSourceVerifier(ctx, current, origin) {
		t.Fatal("chained scope-audit recovery")
	}
}
