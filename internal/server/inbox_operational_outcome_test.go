package server

import (
	"context"
	"github.com/buchin/cuan/internal/config"
	"github.com/buchin/cuan/internal/task"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOperationalOutcomeDoesNotAcceptSafeStopAsCompletion(t *testing.T) {
	d := &task.TaskDetailResponse{Task: task.Task{ExecutionCategory: task.ExecutionCategoryOps, Instructions: inboxReconciliationExecutionContract}}
	for _, outcome := range []string{"", "needs_input", "unfinished", "completed"} {
		decision := requireOperationalOutcome(d, inboxReviewEvaluation{Decision: "pass", RequestedOutcome: outcome, Explanation: "Need the exact account and product."})
		if (decision.Decision == "pass") != (outcome == "completed") {
			t.Fatal(outcome, decision)
		}
	}
	d.Instructions = "An ordinary approved operational task, not a retry."
	if requireOperationalOutcome(d, inboxReviewEvaluation{Decision: "pass", RequestedOutcome: "needs_input", Explanation: "Exact account is unknown."}).Decision != "blocked" {
		t.Fatal("ordinary operation accepted an unresolved identity")
	}
	pending := requireOperationalOutcome(d, inboxReviewEvaluation{Decision: "pass", RequestedOutcome: "unfinished", Explanation: "The approved operation still needs work."})
	if pending.Decision != "revise" || pending.RemainingWork != "implementation" || pending.Revision == "" {
		t.Fatal("agent-fixable work was incorrectly sent to the owner")
	}
	d.ExecutionCategory = task.ExecutionCategoryReadOnly
	if requireOperationalOutcome(d, inboxReviewEvaluation{Decision: "pass"}).Decision != "pass" {
		t.Fatal("ordinary audit changed")
	}
}
func TestOperationalAcceptanceAuditRechecksEvidenceWithoutExecution(t *testing.T) {
	s, d, q := stalledReviewFixture(t, "completed")
	ctx := context.Background()
	d.Instructions += "\n" + inboxReconciliationExecutionContract
	d.ExecutionCategory = task.ExecutionCategoryOps
	d.Status = task.TaskStatusDone
	if err := s.taskSvc.Store().UpdateTask(ctx, &d.Task); err != nil {
		t.Fatal(err)
	}
	if _, err := s.saveReviewAssessment(ctx, d, q, inboxReviewEvaluation{Decision: "pass", Explanation: "Stopped safely with unmatched records."}); err != nil {
		t.Fatal(err)
	}
	s.reconcileOperationalAcceptances(ctx)
	s.reconcileOperationalAcceptances(ctx)
	after, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil || after.Status != task.TaskStatusReview || len(after.Attempts) != 1 {
		t.Fatal("audit restarted execution or failed to restore review", err)
	}
	s.queueInboxTaskReview(ctx, after)
	reviews := reviewRequests(t, s, q.RoomID)
	if len(reviews) != 2 {
		t.Fatal("missing bounded policy review", len(reviews))
	}
	latest := reviews[1]
	if s.inboxReviewedTask(ctx, latest) == nil {
		t.Fatal("audit review not bound to original task")
	}
	output := s.applyInboxReviewEvaluation(ctx, latest, `{"decision":"blocked","requested_outcome":"needs_input","finding":"No unambiguous record.","remaining_work":"external","explanation":"Which account email and product belong to this transfer?","revision":""}`)
	after, _ = s.taskSvc.GetTaskDetail(ctx, d.ID)
	if after.Status != task.TaskStatusBlocked || len(after.Attempts) != 1 || !strings.Contains(output, "Which account") {
		t.Fatal("blocked outcome lost or operation relaunched")
	}
	if _, err := s.taskSvc.GetLaunch(ctx, task.LaunchID(d.ID, latest.RequestID)); err == nil {
		t.Fatal("review created business execution")
	}
}

func TestToolFreeReviewUsesTrustedWorkspaceAndBoundedNativeBudget(t *testing.T) {
	home, bin := t.TempDir(), t.TempDir()
	projectDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(projectDir, "AGENTS.md"), []byte("PROJECT_REVIEW_GUIDANCE_MARKER"), 0600); err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/sh
[ "$PWD" = "$HOME/.cuan-chat-workspace" ] || exit 21
case "$*" in *"--print-timeout 240s"*) ;; *) exit 22;; esac
case "$2" in *"native finish/format-response operation is the only allowed provider tool"*) ;; *) exit 23;; esac
case "$2" in *"PROJECT_REVIEW_GUIDANCE_MARKER"*) ;; *) exit 24;; esac
for arg in "$@";do [ "$arg" != "--add-dir" ] || exit 25;done
printf '%s\n' '{"event":"result","result":{"status":"SUCCESS","response":"{\"decision\":\"blocked\",\"requested_outcome\":\"needs_input\",\"explanation\":\"Which account and product?\",\"revision\":\"\"}"}}'
`
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	installInboxSandboxStub(t, bin)
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	s := &Server{cfg: &config.Config{Environment: "staging"}}
	ctx := context.WithValue(context.Background(), inboxTaskReviewKey{}, true)
	output, failure := s.executeInboxCLI(ctx, "@cuan", "agy", "Review the original operation", home, projectDir, nil)
	if output == "" || failure != "" {
		t.Fatal("tool-free review was not isolated and bounded", failure)
	}
}

func TestOrdinaryOperationalReviewRejectsContradictoryPass(t *testing.T) {
	s, d, q := stalledReviewFixture(t, "queued")
	d.ExecutionCategory = task.ExecutionCategoryOps
	if err := s.taskSvc.Store().UpdateTask(context.Background(), &d.Task); err != nil {
		t.Fatal(err)
	}
	output := s.applyInboxReviewEvaluation(context.Background(), q, `{"decision":"pass","requested_outcome":"needs_input","finding":"No matching record.","remaining_work":"none","explanation":"Please confirm the exact account and product before any operation.","revision":""}`)
	after, err := s.taskSvc.GetTaskDetail(context.Background(), d.ID)
	if err != nil || after.Status != task.TaskStatusBlocked || len(after.Attempts) != 1 || !strings.Contains(output, "exact account") {
		t.Fatal("unmatched operation was accepted or relaunched", err)
	}
	assessment, ok := reviewAssessment(after, q.RequestID)
	if !ok || assessment.Decision != "blocked" || assessment.RemainingWork != "external" {
		t.Fatal("contradictory pass survived durable review")
	}
}
