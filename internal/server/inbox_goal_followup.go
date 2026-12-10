package server

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/task"
)

// Goal-driven follow-up mandate (Fase 2).
//
// An owner-approved plan may record its single outcome (goal), the completion
// criteria that prove it, and a bounded mandate: an ordered list of follow-up
// steps the owner already approved as part of the same outcome. After a step's
// evidence is independently accepted (the same pass gate that advances approved
// phases), the coordinator creates the next follow-up as a real stored task
// without asking again. Anything outside the mandate is never created here:
// evaluation stops, is recorded on the origin task, and the normal
// owner-approval proposal flow decides whether more work happens.
//
// The mandate lives in the immutable approved plan (hashed into the approval
// snapshot) and is rendered readably onto each task's instructions together
// with a digest line, so scope tampering is detectable exactly like approved
// phases. Multi-phase plans and goal mandates are mutually exclusive per plan:
// one plan advances through one deterministic mechanism.

const (
	goalFollowupKind         = "goal_followup"
	goalEvaluationActivity   = "goal_followup_evaluation"
	maxGoalFollowups         = 5
	maxGoalCriteriaItems     = 8
	maxGoalRunes             = 500
	maxGoalCriteriaRunes     = 300
	maxGoalFollowupDescRunes = 2000
)

// inboxGoalFollowup is one ordered follow-on step inside an approved mandate.
type inboxGoalFollowup struct {
	Title              string   `json:"title"`
	Description        string   `json:"description,omitempty"`
	CompletionCriteria []string `json:"completion_criteria,omitempty"`
}

// inboxGoalMandate bounds automatic follow-up creation to the owner's approved
// plan. MaxFollowups defaults to len(Followups) when omitted.
type inboxGoalMandate struct {
	AllowFollowup bool                `json:"allow_followup"`
	MaxFollowups  int                 `json:"max_followups,omitempty"`
	Followups     []inboxGoalFollowup `json:"followups,omitempty"`
}

func cleanGoalCriteria(raw []string) ([]string, bool) {
	if len(raw) > maxGoalCriteriaItems {
		return nil, false
	}
	seen := map[string]bool{}
	var out []string
	for _, item := range raw {
		item = strings.TrimSpace(item)
		if item == "" || len([]rune(item)) > maxGoalCriteriaRunes {
			return nil, false
		}
		key := strings.ToLower(item)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, item)
	}
	return out, true
}

// normalizeGoalPlan validates and normalizes the goal/criteria/mandate fields
// of an approval plan in place. It reports false when the declared mandate is
// malformed or unbounded; callers reject the whole plan then, never silently
// drop mandate scope (the same rule as required_stages).
func normalizeGoalPlan(plan *inboxApprovalPlan) bool {
	plan.Goal = strings.TrimSpace(plan.Goal)
	if len([]rune(plan.Goal)) > maxGoalRunes {
		return false
	}
	criteria, ok := cleanGoalCriteria(plan.CompletionCriteria)
	if !ok {
		return false
	}
	plan.CompletionCriteria = criteria
	if plan.Mandate == nil {
		return true
	}
	m := plan.Mandate
	if !m.AllowFollowup {
		if len(m.Followups) > 0 {
			return false
		}
		m.MaxFollowups = 0
		m.Followups = nil
		return true
	}
	if m.MaxFollowups == 0 {
		m.MaxFollowups = len(m.Followups)
	}
	if m.MaxFollowups < 1 || m.MaxFollowups > maxGoalFollowups || len(m.Followups) > m.MaxFollowups {
		return false
	}
	seenTitles := map[string]bool{}
	for i := range m.Followups {
		f := &m.Followups[i]
		f.Title = strings.TrimSpace(f.Title)
		f.Description = strings.TrimSpace(f.Description)
		if f.Title == "" || len([]rune(f.Title)) > 200 || f.Description == "" || len([]rune(f.Description)) > maxGoalFollowupDescRunes {
			return false
		}
		key := strings.ToLower(f.Title)
		if seenTitles[key] {
			return false
		}
		seenTitles[key] = true
		fc, ok := cleanGoalCriteria(f.CompletionCriteria)
		if !ok {
			return false
		}
		f.CompletionCriteria = fc
	}
	// A mandate follow-up sequence and a regex multi-phase plan are two
	// different advancement mechanisms; one approved plan uses at most one.
	if len(m.Followups) > 0 && len(multiPhaseOutcomes(plan.Description)) >= 2 {
		return false
	}
	return true
}

type goalMandateDigestInput struct {
	Goal               string            `json:"goal,omitempty"`
	CompletionCriteria []string          `json:"completion_criteria,omitempty"`
	Mandate            *inboxGoalMandate `json:"mandate,omitempty"`
}

func goalMandateDigest(plan inboxApprovalPlan) string {
	raw, _ := json.Marshal(goalMandateDigestInput{Goal: plan.Goal, CompletionCriteria: plan.CompletionCriteria, Mandate: plan.Mandate})
	return task.LaunchInstructionsHash(string(raw))
}

// approvedGoalMandateDigest extracts the server-recorded mandate digest line
// from task instructions, if present.
func approvedGoalMandateDigest(instructions string) (string, bool) {
	const marker = "Approved goal mandate:"
	for from := 0; from < len(instructions); {
		at := strings.Index(instructions[from:], marker)
		if at < 0 {
			return "", false
		}
		at += from
		if at == 0 || instructions[at-1] == '\n' {
			fields := strings.Fields(instructions[at+len(marker):])
			if len(fields) == 0 {
				return "", false
			}
			return fields[0], true
		}
		from = at + len(marker)
	}
	return "", false
}

// goalMandateBlock renders the human-readable, digest-bound mandate recorded
// on a task created from the approved plan. Empty when the plan declares no
// goal, criteria or mandate at all (legacy plans stay byte-identical).
func goalMandateBlock(plan inboxApprovalPlan) string {
	if strings.TrimSpace(plan.Goal) == "" && len(plan.CompletionCriteria) == 0 && plan.Mandate == nil {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "\n\nApproved goal mandate: %s\n", goalMandateDigest(plan))
	if plan.Goal != "" {
		fmt.Fprintf(&b, "Goal: %s\n", plan.Goal)
	}
	if len(plan.CompletionCriteria) > 0 {
		b.WriteString("Completion criteria:\n")
		for _, c := range plan.CompletionCriteria {
			fmt.Fprintf(&b, "- %s\n", c)
		}
	}
	switch {
	case plan.Mandate == nil || !plan.Mandate.AllowFollowup:
		b.WriteString("Mandate: no automatic follow-up is authorized by this plan; further work requires a new owner-approved plan.\n")
	default:
		fmt.Fprintf(&b, "Mandate: after accepted evidence, Cuan may create up to %d ordered follow-up task(s) without re-approval:\n", plan.Mandate.MaxFollowups)
		for i, f := range plan.Mandate.Followups {
			fmt.Fprintf(&b, "%d. %s\n", i+1, f.Title)
		}
	}
	b.WriteString("Work outside this mandate (new scope, payment, identity, or product decisions) must stop and escalate to the PO; never create it automatically.")
	return strings.TrimRight(b.String(), "\n")
}

// goalOriginDoD is the origin task's checklist from the recorded completion
// criteria, when the plan declares any.
func goalOriginDoD(plan inboxApprovalPlan) []task.DoDItem {
	if len(plan.CompletionCriteria) == 0 {
		return nil
	}
	items := make([]task.DoDItem, 0, len(plan.CompletionCriteria))
	for _, c := range plan.CompletionCriteria {
		items = append(items, task.DoDItem{Text: truncateRunes(strings.TrimSpace(c), 500)})
	}
	return items
}

// goalFollowupDoD is a follow-up task's checklist from its own criteria, or
// its title when it declares none.
func goalFollowupDoD(spec inboxGoalFollowup) []task.DoDItem {
	if len(spec.CompletionCriteria) == 0 {
		return []task.DoDItem{{Text: truncateRunes(strings.TrimSpace(spec.Title), 500)}}
	}
	items := make([]task.DoDItem, 0, len(spec.CompletionCriteria))
	for _, c := range spec.CompletionCriteria {
		items = append(items, task.DoDItem{Text: truncateRunes(strings.TrimSpace(c), 500)})
	}
	return items
}

func doDTextsMatch(items []task.DoDItem, expected []task.DoDItem) bool {
	if len(items) != len(expected) {
		return false
	}
	for i := range items {
		if strings.TrimSpace(items[i].Text) != strings.TrimSpace(expected[i].Text) {
			return false
		}
	}
	return true
}

// goalLineageOf returns the parsed approved_phase-shaped receipt of a task,
// or nil when it has none that belongs to it.
func goalLineageOf(d *task.TaskDetailResponse) *phaseLineage {
	if d == nil {
		return nil
	}
	for _, event := range d.Activities {
		if event == nil || event.ID != phaseReceiptID(d.ID) || event.TaskID != d.ID || event.Author != "cuan-plan" || event.ActivityType != "approved_phase" {
			continue
		}
		var value phaseLineage
		if json.Unmarshal([]byte(event.Message), &value) == nil && value.TaskID == d.ID {
			return &value
		}
	}
	return nil
}

// parentGoalFollowupIndex reports how many mandate follow-ups have already
// completed at the parent: 0 for the origin task, the receipt's 1-based index
// for a follow-up child, and -1 when the parent chain is not a goal chain.
func parentGoalFollowupIndex(approval *phaseApproval, parent *task.TaskDetailResponse) int {
	if approval == nil || approval.Root == nil || parent == nil {
		return -1
	}
	if parent.ID == approval.Root.ID {
		return 0
	}
	lineage := goalLineageOf(parent)
	if lineage == nil || lineage.Kind != goalFollowupKind || lineage.FollowupIndex < 1 {
		return -1
	}
	return lineage.FollowupIndex
}

type goalFollowupTarget struct {
	Index int // 1-based position inside the mandate
	Spec  inboxGoalFollowup
	Total int
}

// Goal follow-up states for a just-accepted parent task.
const (
	goalStateNext      = "next"
	goalStateExhausted = "exhausted"
	goalStateNone      = "none"
)

// goalFollowupState decides, from the approved mandate and the parent's place
// in its chain, whether a follow-up may start, the mandate is exhausted (stop
// and record), or the plan carries no follow-up authority at all.
func goalFollowupState(approval *phaseApproval, parent *task.TaskDetailResponse) (*goalFollowupTarget, string) {
	if approval == nil || approval.Plan == nil || parent == nil {
		return nil, goalStateNone
	}
	m := approval.Plan.Plan.Mandate
	if m == nil || !m.AllowFollowup {
		return nil, goalStateNone
	}
	completed := parentGoalFollowupIndex(approval, parent)
	if completed < 0 {
		return nil, goalStateNone
	}
	next := completed + 1
	if next > len(m.Followups) || next > m.MaxFollowups {
		return nil, goalStateExhausted
	}
	return &goalFollowupTarget{Index: next, Spec: m.Followups[next-1], Total: len(m.Followups)}, goalStateNext
}

type goalFollowupEvaluation struct {
	Version         int    `json:"version"`
	Decision        string `json:"decision"` // followup_created | mandate_exhausted_stop
	RootTaskID      string `json:"root_task_id"`
	ParentTaskID    string `json:"parent_task_id"`
	ParentAttemptID string `json:"parent_attempt_id,omitempty"`
	EvidenceDigest  string `json:"evidence_digest,omitempty"`
	FollowupIndex   int    `json:"followup_index,omitempty"`
	FollowupsTotal  int    `json:"followups_total,omitempty"`
	MaxFollowups    int    `json:"max_followups,omitempty"`
	ChildTaskID     string `json:"child_task_id,omitempty"`
}

// recordGoalFollowupEvaluation persists the evidence-based mandate decision on
// the parent task. The activity ID is deterministic per parent attempt and
// decision, so handoff replay never duplicates the record.
func (s *Server) recordGoalFollowupEvaluation(ctx context.Context, approval *phaseApproval, parent *task.TaskDetailResponse, decision string, followupIndex int, childTaskID string) error {
	if s == nil || s.taskSvc == nil || approval == nil || approval.Root == nil || parent == nil || parent.LatestAttempt == nil {
		return phaseDenied("goal evaluation context unavailable")
	}
	m := approval.Plan.Plan.Mandate
	eval := goalFollowupEvaluation{
		Version:         1,
		Decision:        decision,
		RootTaskID:      approval.Root.ID,
		ParentTaskID:    parent.ID,
		ParentAttemptID: parent.LatestAttempt.ID,
		EvidenceDigest:  inboxReviewEvidenceDigest(parent),
		FollowupIndex:   followupIndex,
		ChildTaskID:     childTaskID,
	}
	if m != nil {
		eval.FollowupsTotal = len(m.Followups)
		eval.MaxFollowups = m.MaxFollowups
	}
	raw, err := json.Marshal(eval)
	if err != nil {
		return err
	}
	id := "act_goal_eval_" + delegationMessageID(fmt.Sprintf("%s:%s:%s:%s:%d", approval.Root.ID, parent.ID, parent.LatestAttempt.ID, decision, followupIndex))
	for _, a := range parent.Activities {
		if a != nil && a.ID == id && a.Author == "cuan-plan" && a.ActivityType == goalEvaluationActivity && a.Message == string(raw) {
			return nil
		}
	}
	attemptID := parent.LatestAttempt.ID
	return s.taskSvc.Store().CreateActivity(ctx, &task.TaskActivity{ID: id, TaskID: parent.ID, AttemptID: &attemptID, ActivityType: goalEvaluationActivity, Author: "cuan-plan", Message: string(raw), CreatedAt: time.Now().UTC()})
}

// validateGoalFollowupChild re-checks a goal follow-up child against the
// approved mandate: chain position, own acceptance criteria, and the
// digest-bound mandate lines in its instructions. Called from phaseApproval so
// durable launch authorization revalidates the same facts as phase children.
func validateGoalFollowupChild(plan *approvedInboxPlan, lineage *phaseLineage, predecessor, root, child *task.TaskDetailResponse, predecessorLineage *phaseLineage) error {
	if plan == nil || lineage == nil || predecessor == nil || root == nil || child == nil {
		return phaseDenied("goal follow-up authorization unavailable")
	}
	p := plan.Plan
	m := p.Mandate
	if m == nil || !m.AllowFollowup {
		return phaseDenied("goal follow-up is outside the approved mandate")
	}
	idx := lineage.FollowupIndex
	if idx < 1 || idx > len(m.Followups) || idx > m.MaxFollowups {
		return phaseDenied("goal follow-up position is outside the approved mandate")
	}
	if predecessor.ID == root.ID {
		if idx != 1 {
			return phaseDenied("goal follow-up order could not be verified")
		}
	} else {
		if predecessorLineage == nil || predecessorLineage.Kind != goalFollowupKind || predecessorLineage.FollowupIndex != idx-1 || predecessorLineage.RootTaskID != root.ID {
			return phaseDenied("goal follow-up order could not be verified")
		}
	}
	spec := m.Followups[idx-1]
	if !doDTextsMatch(child.DoDChecklist, goalFollowupDoD(spec)) {
		return phaseDenied("approved goal follow-up acceptance outcome changed")
	}
	digest, found := approvedGoalMandateDigest(child.Instructions)
	if !found || digest != goalMandateDigest(p) {
		return phaseDenied("approved goal mandate changed")
	}
	return nil
}

// goalFollowupInstructions builds the stored instructions of a mandate
// follow-up task: the approved step scope plus the recorded goal, criteria,
// mandate bounds and the accepted parent evidence pointer. Server-built, never
// model prose.
func goalFollowupInstructions(approval *phaseApproval, parent *task.TaskDetailResponse, target *goalFollowupTarget, limits string) string {
	p := approval.Plan.Plan
	var b strings.Builder
	b.WriteString("Cuan managed delegation v1.\n")
	b.WriteString(limits)
	fmt.Fprintf(&b, "Approved goal mandate: %s\n", goalMandateDigest(p))
	if p.Goal != "" {
		fmt.Fprintf(&b, "Goal: %s\n", p.Goal)
	}
	if len(p.CompletionCriteria) > 0 {
		b.WriteString("Origin completion criteria:\n")
		for _, c := range p.CompletionCriteria {
			fmt.Fprintf(&b, "- %s\n", c)
		}
	}
	fmt.Fprintf(&b, "\nApproved goal follow-up %d of %d: %s\n\n%s\n", target.Index, target.Total, target.Spec.Title, target.Spec.Description)
	if len(target.Spec.CompletionCriteria) > 0 {
		b.WriteString("\nFollow-up completion criteria:\n")
		for _, c := range target.Spec.CompletionCriteria {
			fmt.Fprintf(&b, "- %s\n", c)
		}
	}
	fmt.Fprintf(&b, "\nMandate limits: at most %d follow-up task(s) may be created without new approval; this is follow-up %d. Work outside this mandate (new scope, payment, identity, or product decisions) must stop and escalate to the PO instead of being executed.\n", p.Mandate.MaxFollowups, target.Index)
	attemptID := ""
	if parent.LatestAttempt != nil {
		attemptID = parent.LatestAttempt.ID
	}
	fmt.Fprintf(&b, "\nOriginating task: %s (attempt %s)\nApproval message: %s\nConversation: %s\n", parent.ID, attemptID, approval.Root.SourceMessageID, parent.SourceRoomID)
	b.WriteString("Execute only this follow-up and report actual verification evidence. When it is accepted, Cuan evaluates the evidence against the recorded goal and criteria before creating any further follow-up.")
	return strings.TrimSpace(b.String())
}
