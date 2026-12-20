package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

func TestInboxReviewPreservesLongScopeAndSavedGuidanceWithoutEnvironment(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	scope := strings.Repeat("Approved scope context. ", 430) + "FINAL_ACCEPTANCE_REQUIREMENT"
	metadata := json.RawMessage(`{"cuan_settings":{"goal":"SAVED_GOAL","instructions":"Inspect real mobile and desktop screenshots","environment":"PRIVATE_TOKEN=secret-fixture"}}`)
	instructions := project.SnapshotProjectGuidance(scope, &project.ProjectResponse{ID: "project", Metadata: metadata})
	d := &task.TaskDetailResponse{Task: task.Task{ID: "task", Instructions: instructions}, LatestAttempt: &task.TaskAttempt{ID: "attempt"}}
	raw := s.inboxReviewData(context.Background(), d)
	var payload map[string]any
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		t.Fatal(err)
	}
	if payload["original_request"] != scope || payload["saved_project_goal"] != "SAVED_GOAL" || payload["saved_project_instructions"] != "Inspect real mobile and desktop screenshots" {
		t.Fatal("review lost saved acceptance context")
	}
	if strings.Contains(raw, "PRIVATE_TOKEN") || strings.Contains(raw, "secret-fixture") || strings.Contains(raw, "cuan-project-context") {
		t.Fatal("review included execution snapshot")
	}
	if d.Instructions != instructions {
		t.Fatal("review mutated saved instructions")
	}
}

func TestInboxReviewSurfacesInvalidSavedGuidanceWithoutRawSnapshot(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	d := &task.TaskDetailResponse{Task: task.Task{Instructions: "Approved scope\n\nProject guidance snapshot:\n```cuan-project-context\nPRIVATE_BROKEN_SNAPSHOT\n```"}, LatestAttempt: &task.TaskAttempt{ID: "attempt"}}
	raw := s.inboxReviewData(context.Background(), d)
	var payload map[string]any
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		t.Fatal(err)
	}
	if payload["project_guidance_error"] == "" || payload["original_request"] != "Approved scope" || strings.Contains(raw, "PRIVATE_BROKEN_SNAPSHOT") {
		t.Fatal("invalid guidance was silently accepted or exposed")
	}
}

func TestInboxReviewNeverTurnsSafetyInstructionsIntoAcceptanceCriteria(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	instructions := "Carry out the approved operation and verify its result.\n\n" + inboxReconciliationExecutionContract
	d := &task.TaskDetailResponse{Task: task.Task{ID: "task", Instructions: instructions}, LatestAttempt: &task.TaskAttempt{ID: "attempt"}}
	var payload struct {
		Original  string         `json:"original_request"`
		Checklist []task.DoDItem `json:"acceptance_checklist"`
	}
	if err := json.Unmarshal([]byte(s.inboxReviewData(context.Background(), d)), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Checklist) != 0 || !strings.Contains(payload.Original, "Carry out the approved operation") {
		t.Fatal("runtime rules became a substitute acceptance checklist")
	}
	d.DoDChecklist = []task.DoDItem{{Text: "The original operation is verified", Completed: true, Evidence: "Current record inspected by the task"}}
	if err := json.Unmarshal([]byte(s.inboxReviewData(context.Background(), d)), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Checklist) != 1 || !payload.Checklist[0].Completed || payload.Checklist[0].Evidence == "" {
		t.Fatal("saved acceptance evidence was changed")
	}
}

func TestInboxReviewShowsPreparedShipLogApprovalBeforeDelivery(t *testing.T) {
	s, d, _ := stalledReviewFixture(t, "completed")
	d.Title = "DevNull Daily Ship Log"
	d.Summary = "Fixture coverage was extended for Inbox."
	attemptID := d.LatestAttempt.ID
	d.Activities = append(d.Activities, &task.TaskActivity{
		TaskID: d.ID, AttemptID: &attemptID, ActivityType: "agent_report", NewStatus: task.TaskStatusReview,
	})
	raw := s.inboxReviewData(context.Background(), d)
	var payload struct {
		PreparedApproval *inboxApprovalPlan `json:"prepared_inbox_approval"`
	}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		t.Fatal(err)
	}
	if p := payload.PreparedApproval; p == nil || p.ApproveLabel != devNullApproveLabel || !strings.Contains(p.Description, d.Summary) {
		t.Fatal("review did not receive the same approval payload the completion delivery prepares")
	}
	if !strings.Contains(inboxReviewInstruction(raw), "The card cannot be visible in Inbox until the platform accepts this report") {
		t.Fatal("the review omitted the delivery dependency")
	}
}

func TestInboxReviewDistinguishesPassingRunnerChecksFromWorkerReport(t *testing.T) {
	s, d, _ := stalledReviewFixture(t, "completed")
	d.CompleteNote = "The worker's TypeScript invocation was interrupted."
	attemptID := d.LatestAttempt.ID
	receipt := &task.TaskActivity{
		ID: "verification:" + attemptID, TaskID: d.ID, AttemptID: &attemptID,
		ActivityType: task.ActivityTypeRunnerVerification, Author: d.LatestAttempt.RunnerID,
		Message: `{"summary":"Project verification: test.sh --fast (exit 0)"}`,
	}
	d.Activities = append(d.Activities, receipt)
	if raw := s.inboxReviewData(context.Background(), d); !strings.Contains(raw, `"native_project_checks_passed":true`) {
		t.Fatal("missing current passing native check")
	}
	receipt.Author = d.AssignedAgent
	if raw := s.inboxReviewData(context.Background(), d); strings.Contains(raw, `"native_project_checks_passed"`) {
		t.Fatal("an agent-authored event cannot establish passing native checks")
	}
}
