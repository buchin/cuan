package task

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

const (
	ActivityTypeAgentDeliverables       = "agent_deliverables"
	ActivityTypeCoordinatorDeliverables = "coordinator_deliverables"
)

// AgentReport deliberately cannot change human instructions, assignments.
type AgentReport struct {
	Title        *string    `json:"title,omitempty"`
	Priority     *string    `json:"priority,omitempty"`
	Summary      *string    `json:"summary,omitempty"`
	CompleteNote *string    `json:"complete_note,omitempty"`
	Checklist    *[]DoDItem `json:"dod_checklist,omitempty"`
	Deliverables []string   `json:"deliverables,omitempty"`
	CommitSHA    *string    `json:"commit_sha,omitempty"`
	TestSummary  *string    `json:"test_summary,omitempty"`
	Progress     string     `json:"progress,omitempty"`
	State        string     `json:"state,omitempty"`
	ResultKind   string     `json:"result_kind,omitempty"`
}

// NormalizeDeliverables trims, deduplicates, and bounds concrete user-requested
// deliverable items so chat completion messages stay readable and safe.
func NormalizeDeliverables(items []string) ([]string, error) {
	if len(items) == 0 {
		return nil, nil
	}
	seen := make(map[string]bool, len(items))
	out := make([]string, 0, len(items))
	totalRunes := 0
	for _, raw := range items {
		item := strings.TrimSpace(strings.ReplaceAll(raw, "\r\n", "\n"))
		if item == "" {
			continue
		}
		if reportTemplatePlaceholder(item) {
			return nil, fmt.Errorf("replace the reporting example's placeholder with actual deliverable output")
		}
		runes := len([]rune(item))
		if runes > 2000 {
			return nil, fmt.Errorf("deliverable item too long")
		}
		totalRunes += runes
		if totalRunes > 12000 {
			return nil, fmt.Errorf("deliverables too long")
		}
		if seen[item] {
			continue
		}
		seen[item] = true
		out = append(out, item)
		if len(out) > 30 {
			return nil, fmt.Errorf("too many deliverables")
		}
	}
	return out, nil
}

func decodeDeliverablesActivity(message string) []string {
	var raw []string
	if json.Unmarshal([]byte(message), &raw) != nil {
		return nil
	}
	clean, err := NormalizeDeliverables(raw)
	if err != nil {
		return nil
	}
	return clean
}

// AttemptDeliverables returns concrete deliverables reported for the latest
// attempt, preventing stale deliverables from earlier failed attempts from leaking.
func AttemptDeliverables(d *TaskDetailResponse) []string {
	if d == nil || d.LatestAttempt == nil {
		return nil
	}
	return latestDeliverablesByType(d.Activities, ActivityTypeAgentDeliverables, d.LatestAttempt.ID)
}

// TaskDeliverables returns verified concrete deliverables for display in chat
// and task details, preferring coordinator-accepted items over raw worker items.
func TaskDeliverables(d *TaskDetailResponse) []string {
	if d == nil {
		return nil
	}
	attemptID := ""
	if d.LatestAttempt != nil {
		attemptID = d.LatestAttempt.ID
	}
	if attemptID != "" {
		if coord := latestDeliverablesByType(d.Activities, ActivityTypeCoordinatorDeliverables, attemptID); len(coord) > 0 {
			return coord
		}
		if agentItems := latestDeliverablesByType(d.Activities, ActivityTypeAgentDeliverables, attemptID); len(agentItems) > 0 {
			return agentItems
		}
		return nil
	}
	if coord := latestDeliverablesByType(d.Activities, ActivityTypeCoordinatorDeliverables, ""); len(coord) > 0 {
		return coord
	}
	return latestDeliverablesByType(d.Activities, ActivityTypeAgentDeliverables, "")
}

func latestDeliverablesByType(activities []*TaskActivity, activityType, attemptID string) []string {
	var selected *TaskActivity
	for _, a := range activities {
		if a == nil || a.ActivityType != activityType {
			continue
		}
		if attemptID != "" {
			if a.AttemptID == nil || *a.AttemptID != attemptID {
				continue
			}
		}
		if selected == nil || a.CreatedAt.After(selected.CreatedAt) || (a.CreatedAt.Equal(selected.CreatedAt) && a.ID > selected.ID) {
			selected = a
		}
	}
	if selected == nil {
		return nil
	}
	return decodeDeliverablesActivity(selected.Message)
}

func (s *Service) RequireAgentReport(ctx context.Context, taskID, attemptID, author string) error {
	return s.store.CreateActivity(ctx, &TaskActivity{ID: generateID("act"), TaskID: taskID, AttemptID: &attemptID, ActivityType: "agent_contract", Author: author, NewStatus: "pending", Message: "Agent reporting enabled for this session.", CreatedAt: time.Now().UTC()})
}
func (s *Service) ReportAgent(ctx context.Context, taskID, attemptID, author string, r AgentReport) (*Task, error) {
	return s.reportAgent(ctx, taskID, attemptID, author, r, false)
}

// StageAgentReport validates the complete result but saves it as a checkpoint.
// The transport must confirm artifact delivery before submitting ReportAgent.
// This keeps terminal completion observers from stopping an in-flight delivery.
func (s *Service) StageAgentReport(ctx context.Context, taskID, attemptID, author string, r AgentReport) (*Task, error) {
	return s.reportAgent(ctx, taskID, attemptID, author, r, true)
}

func (s *Service) reportAgent(ctx context.Context, taskID, attemptID, author string, r AgentReport, pendingDelivery bool) (*Task, error) {
	if r.State == "" && r.CompleteNote != nil && strings.TrimSpace(*r.CompleteNote) != "" && strings.TrimSpace(r.Progress) == "" {
		return nil, fmt.Errorf("%w: completion evidence requires an explicit state: review, blocked or done for a final result; progress to save a checkpoint and continue", ErrInvalidTaskInput)
	}
	if r.Title == nil && r.Priority == nil && r.Summary == nil && r.CompleteNote == nil && r.Checklist == nil && r.CommitSHA == nil && r.TestSummary == nil && len(r.Deliverables) == 0 && strings.TrimSpace(r.Progress) == "" && (r.State == "" || r.State == "progress") {
		return nil, fmt.Errorf("%w: send metadata, a progress checkpoint or a result", ErrInvalidTaskInput)
	}
	s.attemptMu.Lock()
	defer s.attemptMu.Unlock()
	s.taskMu.Lock()
	defer s.taskMu.Unlock()
	a, e := s.store.GetLatestAttempt(ctx, taskID)
	if e != nil {
		return nil, e
	}
	if a.ID != attemptID || a.Status != AttemptStatusRunning {
		return nil, ErrAttemptFinal
	}
	t, e := s.store.GetTask(ctx, taskID)
	if e != nil {
		return nil, e
	}
	if t.Status != TaskStatusDoing {
		return nil, ErrRequestConflict
	}
	expectedUpdatedAt := t.UpdatedAt
	var activities []*TaskActivity
	bad := func(message string) (*Task, error) { return nil, fmt.Errorf("%w: %s", ErrInvalidTaskInput, message) }
	if r.Title != nil {
		v := strings.TrimSpace(*r.Title)
		if v == "" || len([]rune(v)) > 200 {
			return bad("title must contain1–200 characters")
		}
		t.Title = v
	}
	if r.Priority != nil {
		switch *r.Priority {
		case PriorityLow, PriorityNormal, PriorityHigh, PriorityUrgent:
			t.Priority = *r.Priority
		default:
			return bad("invalid priority")
		}
	}
	if r.Summary != nil {
		if reportTemplatePlaceholder(*r.Summary) {
			return bad("replace the reporting example's placeholder with actual findings")
		}
		if len([]rune(*r.Summary)) > 12000 {
			return bad("summary too long")
		}
		t.Summary = strings.TrimSpace(*r.Summary)
	}
	if r.CompleteNote != nil {
		if reportTemplatePlaceholder(*r.CompleteNote) {
			return bad("replace the reporting example's placeholder with actual verification evidence")
		}
		if len([]rune(*r.CompleteNote)) > 16000 {
			return bad("completion evidence too long")
		}
		t.CompleteNote = strings.TrimSpace(*r.CompleteNote)
	}
	// Final handoff must describe this attempt's observations, not silently
	// inherit checked criteria from an earlier attempt. An unmet criterion may
	// be reviewed honestly with Completed=false and a factual gap.
	if (r.State == "review" || r.State == "done") && len(t.DoDChecklist) > 0 {
		if r.Checklist == nil {
			return bad("final review requires current evidence for every original criterion; read task get and submit dod_checklist preserving IDs, text and order")
		}
		for _, item := range *r.Checklist {
			if strings.TrimSpace(item.Evidence) == "" || reportTemplatePlaceholder(item.Evidence) {
				return bad("each original criterion needs current observed evidence or a factual unmet gap; use completed=false for unmet criteria, or state blocked for a blocker")
			}
		}
	}
	if r.Checklist != nil {
		if e = validateChecklist(*r.Checklist); e != nil {
			return nil, e
		}
		if len(t.DoDChecklist) > 0 {
			if len(*r.Checklist) != len(t.DoDChecklist) {
				return bad("report evidence against the original criteria; do not add or remove approved scope")
			}
			for i, item := range *r.Checklist {
				if item.Text != t.DoDChecklist[i].Text || (t.DoDChecklist[i].ID != "" && item.ID != t.DoDChecklist[i].ID) {
					return bad("preserve the original acceptance criterion text and order")
				}
				if item.NotApplicable && !t.DoDChecklist[i].NotApplicable {
					return bad("agents cannot waive acceptance criteria; report the unmet criterion with evidence for coordinator review")
				}
			}
		} else {
			for _, item := range *r.Checklist {
				if item.NotApplicable {
					return bad("agents cannot waive acceptance criteria; report the unmet criterion with evidence for coordinator review")
				}
			}
		}
		t.DoDChecklist = append([]DoDItem{}, (*r.Checklist)...)
	}
	if r.CommitSHA != nil {
		policy, err := AttemptPublicationPolicy(ctx, s.store, t, attemptID)
		if err != nil {
			return nil, err
		}
		if policy.ReadOnlyRepository && *r.CommitSHA != t.CommitSHA {
			return bad("read-only verification cannot replace the implementation commit; omit commit_sha and report the observed revision in verification evidence")
		}
		if len(*r.CommitSHA) > 100 {
			return bad("commit reference too long")
		}
		t.CommitSHA = *r.CommitSHA
	}
	if r.TestSummary != nil {
		if len([]rune(*r.TestSummary)) > 12000 {
			return bad("test summary too long")
		}
		t.TestSummary = *r.TestSummary
	}
	if len([]rune(r.Progress)) > 2000 {
		return bad("progress message too long")
	}
	cleanDeliverables, delivErr := NormalizeDeliverables(r.Deliverables)
	if delivErr != nil {
		return bad(delivErr.Error())
	}
	if r.State == "" {
		r.State = "progress"
	}
	switch r.State {
	case "progress", "review", "blocked", "done":
	default:
		return bad("state must be progress, review, blocked or done")
	}
	if r.State != "progress" && (r.Summary == nil || r.CompleteNote == nil || t.Summary == "" || t.CompleteNote == "") {
		return bad("a result requires summary and completion evidence")
	}
	// Answers remain reviewable; implementation completion is an explicit agent decision.
	if r.State == "done" && r.ResultKind == "answer" {
		r.State = "review"
	}
	if r.State == "done" {
		own, err := AttemptAcceptanceOwnership(ctx, s.store, t, attemptID)
		if err != nil {
			return nil, err
		}
		if gaps := AcceptanceGapsFor(t, own); len(gaps) > 0 {
			return bad(strings.Join(gaps, " "))
		}
	}
	if r.ResultKind != "" && (r.State == "progress" || (r.ResultKind == "answer" && r.State != "review") || (r.ResultKind != "answer" && r.ResultKind != "implementation")) {
		return bad("result_kind requires a final report and must be answer or implementation")
	}
	if pendingDelivery {
		r.State = "progress"
		r.ResultKind = ""
		r.Progress = StagedReportProgress
	}
	t.UpdatedAt = time.Now().UTC()
	// One-line envelope first so the stored activity always opens with the
	// structural marker both parsers recognise; the worker's Progress text
	// follows it (bounded by runes, not lines). A final result whose first
	// line was raw Progress stayed plain chat in Go and web for identical
	// reasons — the envelope is the single opening both grammars skip.
	message := "Agent report: " + r.State
	if progress := strings.TrimSpace(r.Progress); progress != "" {
		message += "\n\n" + progress
	}
	if r.State == "progress" && r.Summary != nil {
		message += "\n\n" + t.Summary
	}
	if r.State != "progress" {
		// CanonicalReportHeading opens the body so the structured report is
		// recognised by ReportFormOf (Go) and parseTaskReportMessage (web)
		// without any keyword fallback; the Work summary / Verification
		// sections stay because task pages parse them directly.
		message += "\n\n" + CanonicalReportHeading + "\n\n## Work summary\n" + t.Summary + "\n\n## Verification\n" + t.CompleteNote
	}
	stamp := time.Now().UTC()
	if r.State != "progress" {
		kind := r.ResultKind
		if kind == "" {
			if NormalizeExecutionCategory(t.ExecutionCategory) == ExecutionCategoryReadOnly {
				kind = "answer"
			} else {
				kind = "implementation"
			}
		}
		activities = append(activities, &TaskActivity{ID: generateID("act"), TaskID: taskID, AttemptID: &attemptID, ActivityType: "agent_result_kind", Author: author, NewStatus: kind, Message: "Result type reported by agent: " + kind, CreatedAt: stamp})
	}
	if len(cleanDeliverables) > 0 {
		if encoded, err := json.Marshal(cleanDeliverables); err == nil {
			activities = append(activities, &TaskActivity{ID: generateID("act"), TaskID: taskID, AttemptID: &attemptID, ActivityType: ActivityTypeAgentDeliverables, Author: author, NewStatus: r.State, Message: string(encoded), CreatedAt: stamp})
		}
	}
	activities = append(activities, &TaskActivity{ID: generateID("act"), TaskID: taskID, AttemptID: &attemptID, ActivityType: "agent_report", Author: author, NewStatus: r.State, Message: message, CreatedAt: stamp})
	completion, ok := s.store.(CompletionStore)
	if !ok {
		return nil, ErrRequestConflict
	}
	if e = completion.CompleteExecution(ctx, a, t, nil, expectedUpdatedAt, a.RunnerID, a.RunnerID != "local_terminal", activities...); e != nil {
		return nil, e
	}

	return t, nil
}

func reportTemplatePlaceholder(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "<summary>", "<concise summary of work done>", "<detailed dod verification evidence>", "<observed result>", "<deliverable>":
		return true
	}
	return false
}

func (s *Service) AgentReviewReady(ctx context.Context, taskID, attemptID string) (bool, error) {
	t, e := s.store.GetTask(ctx, taskID)
	if e != nil {
		return false, e
	}
	acts, e := s.store.ListActivities(ctx, taskID)
	if e != nil {
		return false, e
	}
	required := false
	var last *TaskActivity
	for _, a := range acts {
		if a.AttemptID == nil || *a.AttemptID != attemptID {
			continue
		}
		if a.ActivityType == "agent_contract" {
			required = true
		}
		if a.ActivityType == "agent_report" && (last == nil || a.CreatedAt.After(last.CreatedAt)) {
			last = a
		}
	}
	if !required {
		return true, nil
	}
	return last != nil && (last.NewStatus == "review" || last.NewStatus == "done") && strings.TrimSpace(t.Summary) != "" && strings.TrimSpace(t.CompleteNote) != "", nil
}
