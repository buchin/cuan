package server

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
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
// ActionCategory is the sparse structured contract for sensitive steps: it is
// declared in the owner-approved plan and cross-checked at creation time
// against the step's own content and fields — a declaration never clears a
// step whose content is sensitive work of another category. Payment steps
// must carry Amount and a PayeeRef distinct from that amount; identity
// steps an IdentityRef document identifier; product steps an approved
// ProductRef. ScopeKey is the stable scope identity used to deduplicate
// against pre-existing active tasks by scope, not by title text.
type inboxGoalFollowup struct {
	Title              string   `json:"title"`
	Description        string   `json:"description,omitempty"`
	CompletionCriteria []string `json:"completion_criteria,omitempty"`
	ActionCategory     string   `json:"action_category,omitempty"` // general | payment | identity | product
	Amount             string   `json:"amount,omitempty"`
	PayeeRef           string   `json:"payee_ref,omitempty"`
	IdentityRef        string   `json:"identity_ref,omitempty"`
	ProductRef         string   `json:"product_ref,omitempty"`
	ScopeKey           string   `json:"scope_key,omitempty"`
}

const (
	goalCategoryGeneral  = "general"
	goalCategoryPayment  = "payment"
	goalCategoryIdentity = "identity"
	goalCategoryProduct  = "product"
	goalCategoryUnknown  = "unspecified"
)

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
	seenScopes := map[string]bool{}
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
		if !normalizeGoalFollowupContract(f) {
			return false
		}
		if f.ScopeKey != "" {
			if seenScopes[f.ScopeKey] {
				return false
			}
			seenScopes[f.ScopeKey] = true
		}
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
			fmt.Fprintf(&b, "%d. %s", i+1, f.Title)
			if f.ActionCategory != "" {
				fmt.Fprintf(&b, " (category: %s)", f.ActionCategory)
			}
			if f.ScopeKey != "" {
				fmt.Fprintf(&b, " (scope: %s)", f.ScopeKey)
			}
			b.WriteString("\n")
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
	Decision        string `json:"decision"` // followup_created | mandate_exhausted_stop | po_decision_required_stop | duplicate_active_stop
	RootTaskID      string `json:"root_task_id"`
	ParentTaskID    string `json:"parent_task_id"`
	ParentAttemptID string `json:"parent_attempt_id,omitempty"`
	EvidenceDigest  string `json:"evidence_digest,omitempty"`
	FollowupIndex   int    `json:"followup_index,omitempty"`
	FollowupsTotal  int    `json:"followups_total,omitempty"`
	MaxFollowups    int    `json:"max_followups,omitempty"`
	ChildTaskID     string `json:"child_task_id,omitempty"`
	// Reason/Category explain a stop: an ambiguous payment/identity/product
	// follow-up (category set) or a pre-existing active task with the same
	// scope (ExistingTaskID set). A stop never creates a task.
	Reason         string   `json:"reason,omitempty"`
	Category       string   `json:"category,omitempty"`
	ExistingTaskID string   `json:"existing_task_id,omitempty"`
	SearchStatus   string   `json:"search_status,omitempty"` // matched | no_match | unavailable
	SearchQueries  []string `json:"search_queries,omitempty"`
	SearchMessages []string `json:"search_message_ids,omitempty"`
	SearchRooms    []string `json:"search_rooms,omitempty"`
}

type goalEvaluationDetails struct {
	Reason         string
	Category       string
	ExistingTaskID string
	Search         *goalSearchEvidence
}

// recordGoalFollowupEvaluation persists the evidence-based mandate decision on
// the parent task. The activity ID is deterministic per parent attempt and
// decision, so handoff replay never duplicates the record.
func (s *Server) recordGoalFollowupEvaluation(ctx context.Context, approval *phaseApproval, parent *task.TaskDetailResponse, decision string, followupIndex int, childTaskID string, details goalEvaluationDetails) error {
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
	eval.Reason = details.Reason
	eval.Category = details.Category
	eval.ExistingTaskID = details.ExistingTaskID
	if details.Search != nil {
		eval.SearchStatus = details.Search.Status
		eval.SearchQueries = details.Search.Queries
		for _, match := range details.Search.Matches {
			eval.SearchMessages = append(eval.SearchMessages, match.MessageID)
			eval.SearchRooms = append(eval.SearchRooms, match.RoomID)
		}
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
	if _, _, ambiguous := goalFollowupAmbiguity(spec); ambiguous {
		return phaseDenied("goal follow-up lacks a complete structured mandate contract")
	}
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
	fmt.Fprintf(&b, "\nApproved goal follow-up %d of %d: %s\n", target.Index, target.Total, target.Spec.Title)
	if target.Spec.ScopeKey != "" {
		fmt.Fprintf(&b, "Scope key: %s\n", target.Spec.ScopeKey)
	}
	if target.Spec.ActionCategory != "" {
		fmt.Fprintf(&b, "Action category: %s\n", target.Spec.ActionCategory)
	}
	switch target.Spec.ActionCategory {
	case goalCategoryPayment:
		fmt.Fprintf(&b, "Approved payment amount: %s\nApproved payee/reference: %s\n", target.Spec.Amount, target.Spec.PayeeRef)
	case goalCategoryIdentity:
		fmt.Fprintf(&b, "Approved identity reference: %s\n", target.Spec.IdentityRef)
	case goalCategoryProduct:
		fmt.Fprintf(&b, "Approved product reference: %s\n", target.Spec.ProductRef)
	}
	fmt.Fprintf(&b, "\n%s\n", target.Spec.Description)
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

// --- Fase 2 continuation: server-side mandate guards + Fase-1 search use ---
//
// The prompt text alone never stopped anything. These helpers are the server
// enforcement at the one moment that matters, auto-creation of a follow-up.
//
// Ambiguity is a structured contract, not free-text keyword matching: a
// follow-up may be auto-created only when its owner-approved plan declares
// action_category. Sensitive categories must carry their concrete specifics
// in separate fields (payment: amount AND a payee/reference distinct from
// the amount; identity: a document identifier; product: an approved product
// reference). A missing declaration or a missing/invalid required field
// stops creation fail-closed and records a PO-decision stop — paraphrased
// free text can never clear a sensitive step, and an amount can never double
// as its own payee/reference. The declaration is also cross-checked against
// the step's own content: a payment/identity/product step declared general
// (or carrying another category's fields) mismatches and stops, so a
// declaration alone can never wave sensitive work through.

var (
	goalAmountFieldRe  = regexp.MustCompile(`(?i)^\s*(rp|idr|usd|eur|sgd|myr|\$|€|£)?\s*\d[\d.,]*\s*(rupiah|idr|usd|eur|sgd|myr|dollars?)?\s*$`)
	goalAmountTextRe   = regexp.MustCompile(`(?i)(rp|idr|usd|eur|sgd|myr|\$|€|£)\s*[\d][\d.,]*|[\d][\d.,]*\s*(rupiah|idr|usd|eur|sgd|myr|dollars?)`)
	goalRefIDRe        = regexp.MustCompile(`\b[A-Za-z]{1,5}[-_]?\d{3,}\b|\b\d{8,}\b`)
	goalURLRe          = regexp.MustCompile(`(?i)^https?://\S+$|^www\.\S+$`)
	goalScopeKeyRe     = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{2,79}$`)
	goalPaymentTextRe  = regexp.MustCompile(`(?i)\b(?:pay|paid|paying|payment|payments|payable|invoice|invoices|invoiced|transfer|transferred|wire|remit|remits|remitted|remittance|refund|refunded|charge|charges|charged|billing|settle|settles|settled|settlement|disburse|disbursed|disbursement)\b|\b(?:send|release|move|make)\s+(?:the\s+)?(?:money|funds|payment)\b|\boutstanding\s+(?:vendor\s+)?balance\b|\b(?:mem|di|ter)?bayar\b|\b(?:pembayaran|melunasi|pelunasan|penagihan|tagihan|lunasi)\b|\b(?:kirim|kirimkan|transfer)\s+(?:dana|uang)\b`)
	goalIdentityTextRe = regexp.MustCompile(`(?i)\b(?:identity|identitas|passport|paspor|ktp|kyc)\b|\bdokumen\s+diri\b|\b(?:data\s+pribadi|personal\s+data|nomor\s+identitas)\b`)
	goalProductTextRe  = regexp.MustCompile(`(?i)\b(?:change|changed|changing|rename|renamed|renaming|replace|replaced|switch|switching|rebrand|migrate|update|updated|ganti|mengubah|ubah|mengganti|merename|perbarui|memperbarui)\b[^.\n]{0,30}\b(?:product|produk)\b|\b(?:product|produk)\b[^.\n]{0,20}\b(?:change|changed|rename|renamed|baru|new)\b`)
)

// normalizeGoalFollowupContract trims and validates the sparse structured
// fields of one follow-up at plan-parse time. Malformed shapes (unknown
// category, invalid scope key, sensitive fields declared for the wrong
// category, overlong values) reject the whole plan instead of being silently
// dropped — the same rule as duplicate titles. Missing required fields for a
// declared sensitive category are NOT rejected here: the plan may be
// approved as-is and the creation-time guard stops with a recorded PO
// decision, so the PO's decision point is preserved.
func normalizeGoalFollowupContract(f *inboxGoalFollowup) bool {
	f.ActionCategory = strings.ToLower(strings.TrimSpace(f.ActionCategory))
	f.Amount = strings.TrimSpace(f.Amount)
	f.PayeeRef = strings.TrimSpace(f.PayeeRef)
	f.IdentityRef = strings.TrimSpace(f.IdentityRef)
	f.ProductRef = strings.TrimSpace(f.ProductRef)
	f.ScopeKey = strings.ToLower(strings.TrimSpace(f.ScopeKey))
	for _, v := range []string{f.Amount, f.PayeeRef, f.IdentityRef, f.ProductRef} {
		if len([]rune(v)) > 200 {
			return false
		}
	}
	switch f.ActionCategory {
	case "", goalCategoryGeneral:
		if f.Amount != "" || f.PayeeRef != "" || f.IdentityRef != "" || f.ProductRef != "" {
			return false
		}
	case goalCategoryPayment:
		if f.IdentityRef != "" || f.ProductRef != "" {
			return false
		}
	case goalCategoryIdentity:
		if f.Amount != "" || f.PayeeRef != "" || f.ProductRef != "" {
			return false
		}
	case goalCategoryProduct:
		if f.Amount != "" || f.PayeeRef != "" || f.IdentityRef != "" {
			return false
		}
	default:
		return false
	}
	if f.ScopeKey != "" && !goalScopeKeyRe.MatchString(f.ScopeKey) {
		return false
	}
	return true
}

// goalAmountOnlyValue reports whether a structured field value is nothing but
// a nominal amount (e.g. "Rp150000" or "150000"). Such a value can never serve
// as a payee, reference, or identity: the amount must be separate from the
// reference it pays.
func goalAmountOnlyValue(v string) bool {
	v = strings.TrimSpace(v)
	if v == "" {
		return false
	}
	return goalAmountFieldRe.MatchString(v) && (goalAmountTextRe.MatchString(v) || !strings.ContainsAny(v, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"))
}

func goalValidIdentityRef(v string) bool {
	v = strings.TrimSpace(v)
	if len([]rune(v)) < 6 || len([]rune(v)) > 200 || goalAmountTextRe.MatchString(v) {
		return false
	}
	if strings.ContainsAny(v, " \t\r\n") {
		return false
	}
	hasDigit := false
	for _, r := range v {
		if r >= '0' && r <= '9' {
			hasDigit = true
		}
	}
	return hasDigit
}

func goalValidProductRef(v string) bool {
	v = strings.TrimSpace(v)
	if len([]rune(v)) < 3 || len([]rune(v)) > 200 || strings.ContainsAny(v, " \t\r\n") {
		return false
	}
	if goalURLRe.MatchString(v) || goalRefIDRe.MatchString(v) {
		return true
	}
	// A bare slug must still be an identifier, not a descriptive phrase.
	return strings.ContainsAny(v, "-_") && !goalAmountTextRe.MatchString(v)
}

// goalSensitiveTextCategory classifies the step's own content (title,
// description, completion criteria) into a sensitive category, or "" when no
// sensitive indicator is present. It is a cross-check against the declared
// action_category, never a clearance: structured specifics are still
// required for a sensitive step, and a mismatch stops creation (see
// goalContentCategoryMismatch).
func goalSensitiveTextCategory(spec inboxGoalFollowup) string {
	text := spec.Title + "\n" + spec.Description + "\n" + strings.Join(spec.CompletionCriteria, "\n")
	switch {
	case goalPaymentTextRe.MatchString(text):
		return goalCategoryPayment
	case goalIdentityTextRe.MatchString(text):
		return goalCategoryIdentity
	case goalProductTextRe.MatchString(text):
		return goalCategoryProduct
	default:
		return ""
	}
}

// goalLegacyTextCategory only labels a stop for the PO message when a
// follow-up carries no structured declaration at all. It never clears a step.
func goalLegacyTextCategory(spec inboxGoalFollowup) string {
	if cat := goalSensitiveTextCategory(spec); cat != "" {
		return cat
	}
	return goalCategoryUnknown
}

// goalContentCategoryMismatch reports a sensitive category indicated by the
// step's structured fields for a different category, or by its free-text
// content, that does not match the declared category. A step declared
// general whose content is payment/identity/product work therefore stops
// for a PO decision instead of being auto-created on the strength of the
// declaration alone.
func goalContentCategoryMismatch(declared string, spec inboxGoalFollowup) (category, reason string, ambiguous bool) {
	if declared != goalCategoryPayment && (strings.TrimSpace(spec.Amount) != "" || strings.TrimSpace(spec.PayeeRef) != "") {
		return goalCategoryPayment, "follow-up declares " + declared + " but carries payment amount/payee fields; a PO decision is required before Cuan creates it", true
	}
	if declared != goalCategoryIdentity && strings.TrimSpace(spec.IdentityRef) != "" {
		return goalCategoryIdentity, "follow-up declares " + declared + " but carries an identity reference; a PO decision is required before Cuan creates it", true
	}
	if declared != goalCategoryProduct && strings.TrimSpace(spec.ProductRef) != "" {
		return goalCategoryProduct, "follow-up declares " + declared + " but carries a product reference; a PO decision is required before Cuan creates it", true
	}
	if cat := goalSensitiveTextCategory(spec); cat != "" && cat != declared {
		return cat, "follow-up declares " + declared + " but its content indicates " + cat + " work; a PO decision is required before Cuan creates it", true
	}
	return "", "", false
}

// goalFollowupAmbiguity enforces the structured mandate contract at creation
// time. It reports ambiguous only when the step may NOT be auto-created: no
// action_category declaration (fail-closed — paraphrase cannot prove a step
// is non-sensitive), an invalid category, a sensitive category whose
// required structured fields are missing or invalid (amount not separate
// from payee/reference, no document identifier, no approved product
// reference), or a declaration contradicted by the step's own content
// (a payment/identity/product step declared general, or carrying another
// category's fields, stops instead of trusting the declaration). Declared
// general steps whose content is ordinary, and sensitive steps with
// complete, valid structured specifics matching their content, are not
// blocked.
func goalFollowupAmbiguity(spec inboxGoalFollowup) (category, reason string, ambiguous bool) {
	cat := strings.ToLower(strings.TrimSpace(spec.ActionCategory))
	amount := strings.TrimSpace(spec.Amount)
	payee := strings.TrimSpace(spec.PayeeRef)
	switch cat {
	case goalCategoryGeneral:
		return goalContentCategoryMismatch(goalCategoryGeneral, spec)
	case goalCategoryPayment:
		if amount == "" || !goalAmountFieldRe.MatchString(amount) {
			return goalCategoryPayment, "follow-up declares payment without a valid separate amount (amount field); a PO decision is required before Cuan creates it", true
		}
		if payee == "" || goalAmountOnlyValue(payee) || strings.EqualFold(payee, amount) {
			return goalCategoryPayment, "follow-up declares payment without a payee/reference distinct from its amount; a PO decision is required before Cuan creates it", true
		}
		return goalContentCategoryMismatch(goalCategoryPayment, spec)
	case goalCategoryIdentity:
		if !goalValidIdentityRef(spec.IdentityRef) {
			return goalCategoryIdentity, "follow-up declares identity work without a concrete identity_ref document identifier; a PO decision is required before Cuan creates it", true
		}
		return goalContentCategoryMismatch(goalCategoryIdentity, spec)
	case goalCategoryProduct:
		if !goalValidProductRef(spec.ProductRef) {
			return goalCategoryProduct, "follow-up declares a product change without an approved product_ref (spec identifier or link); a PO decision is required before Cuan creates it", true
		}
		return goalContentCategoryMismatch(goalCategoryProduct, spec)
	case "":
		return goalLegacyTextCategory(spec), "follow-up carries no structured action_category declaration, so Cuan cannot prove it is non-sensitive; a PO decision is required before Cuan creates it", true
	default:
		return goalCategoryUnknown, "follow-up declares an invalid action_category, so Cuan cannot prove it is non-sensitive; a PO decision is required before Cuan creates it", true
	}
}

func normalizeGoalScopeTitle(title string) string {
	return strings.Join(strings.Fields(strings.ToLower(strings.TrimSpace(title))), " ")
}

// goalScopeKeyOf extracts the stable scope key rendered onto a task created
// from a mandate follow-up (`Scope key: <key>` line), if present.
func goalScopeKeyOf(instructions string) string {
	for _, line := range strings.Split(instructions, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "Scope key:") {
			fields := strings.Fields(strings.TrimSpace(strings.TrimPrefix(line, "Scope key:")))
			if len(fields) == 1 {
				return strings.ToLower(fields[0])
			}
		}
	}
	return ""
}

// goalScopeGenericTokens are verbs/connectors that describe *how* a step is
// done, not *what scope* it covers. Scope identity lives in the remaining
// distinctive tokens, so a paraphrase that swaps verify/check/re-run still
// matches the same scope while a genuinely different topic does not.
var goalScopeGenericTokens = map[string]bool{
	"verify": true, "verifikasi": true, "check": true, "cek": true, "confirm": true, "konfirmasi": true,
	"run": true, "rerun": true, "re": true, "post": true, "posting": true, "create": true, "buat": true,
	"close": true, "closeout": true, "update": true, "fix": true, "implement": true,
	"do": true, "make": true, "send": true, "kirim": true, "record": true, "catat": true, "evidence": true,
	"bukti": true, "proof": true, "follow": true, "up": true, "task": true, "goal": true, "the": true,
	"dan": true, "untuk": true, "dengan": true, "after": true, "before": true, "sesudah": true, "sebelum": true,
	"a": true, "an": true, "di": true, "ke": true, "dari": true, "yang": true,
	"results": true, "result": true, "hasil": true, "outcome": true, "periksa": true, "memeriksa": true,
	"mengecek": true, "validasi": true, "memvalidasi": true, "pemeriksaan": true, "job": true, "pekerjaan": true,
}

// goalScopeSynonyms canonicalizes scope tokens across English/Indonesian
// paraphrases before comparison, so "lookup" and "pencarian" both mean the
// search scope, and verify/create/fix/send/update synonyms collapse onto
// the generic verb they paraphrase (then drop out as generic). Distinctive
// nouns keep their identity unless they are true translations of each
// other — "distribution" and "search" never merge.
var goalScopeSynonyms = map[string]string{
	"lookup": "search", "look": "search", "find": "search", "finding": "search",
	"cari": "search", "pencarian": "search", "menelusuri": "search", "telusuri": "search",
	"penelusuran": "search", "temukan": "search", "menemukan": "search", "locate": "search",
	"periksa": "verify", "memeriksa": "verify", "periksalah": "verify", "pemeriksaan": "verify",
	"cek": "verify", "mengecek": "verify", "konfirmasi": "verify", "validasi": "verify",
	"memvalidasi": "verify", "validate": "verify", "audit": "verify", "inspect": "verify", "recheck": "verify",
	"membuat": "create", "bangun": "create", "membangun": "create", "prepare": "create",
	"menyiapkan": "create", "siapkan": "create",
	"perbaiki": "fix", "memperbaiki": "fix", "perbaikan": "fix", "repair": "fix", "resolve": "fix",
	"selesaikan": "fix", "menyelesaikan": "fix", "penyelesaian": "fix", "solve": "fix",
	"atasi": "fix", "mengatasi": "fix",
	"kirimkan": "send", "publish": "send", "publikasikan": "send", "terbitkan": "send",
	"perbarui": "update", "memperbarui": "update", "pembaruan": "update", "ganti": "update",
	"mengganti": "update", "ubah": "update", "mengubah": "update", "perubahan": "update",
	"change": "update", "changed": "update",
	"lakukan": "do", "melakukan": "do", "kerjakan": "do", "mengerjakan": "do",
	"temuan":     "results",
	"distribusi": "distribution", "integrasi": "integration", "konfigurasi": "configuration",
	"instalasi": "installation",
}

func goalDistinctiveTokens(title string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.FieldsFunc(strings.ToLower(title), func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9')
	}) {
		if canonical, ok := goalScopeSynonyms[w]; ok {
			w = canonical
		}
		if len(w) < 2 || goalScopeGenericTokens[w] {
			continue
		}
		out[w] = true
	}
	return out
}

// goalTaskScopeTexts derives the scope-bearing texts of a pre-existing task:
// its title, its summary when present, and the first line of its
// instructions. Legacy active/queued tasks carry no scope_key, so their
// scope is derived from these texts instead of requiring the key.
func goalTaskScopeTexts(title, summary, instructions string) []string {
	texts := []string{title}
	if s := strings.TrimSpace(summary); s != "" && s != strings.TrimSpace(title) {
		texts = append(texts, s)
	}
	for _, line := range strings.Split(instructions, "\n") {
		if first := strings.TrimSpace(line); first != "" {
			if first != strings.TrimSpace(title) {
				texts = append(texts, first)
			}
			break
		}
	}
	return texts
}

// goalTitlesSameScope reports whether the follow-up title and a pre-existing
// task title describe the same scope: identical normalized titles, identical
// distinctive-token sets after synonym canonicalization, or distinctive
// sets that mostly contain each other (at least two shared distinctive
// tokens covering >=75% of the smaller set). A single shared topic word is
// never enough.
func goalTitlesSameScope(wantTitle, otherTitle string) bool {
	if normalizeGoalScopeTitle(wantTitle) == normalizeGoalScopeTitle(otherTitle) {
		return true
	}
	want, other := goalDistinctiveTokens(wantTitle), goalDistinctiveTokens(otherTitle)
	if len(want) == 0 || len(other) == 0 {
		return false
	}
	shared := 0
	for tok := range want {
		if other[tok] {
			shared++
		}
	}
	if shared == len(want) && shared == len(other) {
		return true
	}
	smaller := len(want)
	if len(other) < smaller {
		smaller = len(other)
	}
	return shared >= 2 && float64(shared)/float64(smaller) >= 0.75
}

// goalActiveDuplicateTaskID returns the ID of a pre-existing active/queued
// task in the same project with the same scope as the follow-up, excluding
// the deterministic replay child itself. Scope is matched by the follow-up's
// stable scope_key first (rendered onto mandate-created tasks), then by
// same-scope texts derived from the existing task (title, summary, first
// instructions line) after English/Indonesian synonym canonicalization, so
// paraphrased titles — and legacy tasks with no scope_key at all — cannot
// slip a duplicate past the check. Deterministic-ID replay protection alone
// cannot see a task that already exists independently, so this runs before
// every creation.
func (s *Server) goalActiveDuplicateTaskID(ctx context.Context, projectID, excludeTaskID string, spec inboxGoalFollowup) (string, error) {
	if s == nil || s.taskSvc == nil {
		return "", phaseDenied("goal duplicate check unavailable")
	}
	scopeKey := strings.ToLower(strings.TrimSpace(spec.ScopeKey))
	if strings.TrimSpace(spec.Title) == "" && scopeKey == "" {
		return "", nil
	}
	rows, err := s.taskSvc.ListTasks(ctx, task.TaskFilter{ProjectID: projectID})
	if err != nil {
		return "", err
	}
	active := map[string]bool{
		task.TaskStatusBacklog: true, task.TaskStatusQueued: true, task.TaskStatusPending: true,
		task.TaskStatusDoing: true, task.TaskStatusReview: true, task.TaskStatusBlocked: true,
	}
	for _, row := range rows {
		if row == nil || row.ID == excludeTaskID || !active[row.Status] {
			continue
		}
		if scopeKey != "" && goalScopeKeyOf(row.Instructions) == scopeKey {
			return row.ID, nil
		}
		for _, scopeText := range goalTaskScopeTexts(row.Title, row.Summary, row.Instructions) {
			if goalTitlesSameScope(spec.Title, scopeText) {
				return row.ID, nil
			}
		}
	}
	return "", nil
}

type goalSearchMatch struct {
	MessageID    string `json:"message_id"`
	RoomID       string `json:"room_id"`
	Snippet      string `json:"snippet"`
	SourceTaskID string `json:"source_task_id,omitempty"`
	Query        string `json:"query"`
}

type goalSearchEvidence struct {
	Status  string            `json:"status"` // matched | no_match | unavailable
	Queries []string          `json:"queries,omitempty"`
	Matches []goalSearchMatch `json:"matches,omitempty"`
}

var goalSearchStopwords = map[string]bool{
	"verify": true, "verifikasi": true, "search": true, "evidence": true, "bukti": true,
	"post": true, "goal": true, "follow": true, "task": true, "close-out": true, "closeout": true,
	"the": true, "dan": true, "untuk": true, "dengan": true, "after": true, "before": true,
}

// goalSearchQueries derives bounded Fase-1 search queries from the follow-up
// title: ordered two-word phrases first (e.g. "Tebar MCP"), then significant
// single terms. Deterministic, no model involvement.
func goalSearchQueries(title string) []string {
	words := strings.FieldsFunc(strings.ToLower(title), func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-')
	})
	queries := []string{}
	seen := map[string]bool{}
	add := func(q string) {
		q = strings.TrimSpace(q)
		if q == "" || seen[q] || len(queries) >= 6 {
			return
		}
		seen[q] = true
		queries = append(queries, q)
	}
	for i := 0; i+1 < len(words); i++ {
		if !goalSearchStopwords[words[i]] && !goalSearchStopwords[words[i+1]] {
			add(words[i] + " " + words[i+1])
		}
	}
	for _, w := range words {
		if len(w) >= 3 && !goalSearchStopwords[w] {
			add(w)
		}
	}
	return queries
}

// goalFollowupSearchEvidence consumes the Fase-1 cross-room inbox search as
// evidence for the evaluation: it runs the title-derived queries through the
// same storage search the inbox uses, keeps only visible matches in rooms of
// the parent's project (the server-side owner/project boundary; a bound task
// session gains no new read), preferring other rooms so the evidence is
// genuinely cross-room. Search failure is reported honestly as unavailable,
// never invented.
func (s *Server) goalFollowupSearchEvidence(ctx context.Context, projectID, parentRoomID string, spec inboxGoalFollowup) *goalSearchEvidence {
	ev := &goalSearchEvidence{Status: "unavailable", Queries: goalSearchQueries(spec.Title)}
	if s == nil || s.projectStudioRepo == nil || len(ev.Queries) == 0 {
		return ev
	}
	seenMsg := map[string]bool{}
	succeeded := false
	for _, q := range ev.Queries {
		candidates, err := s.projectStudioRepo.SearchMessagesByContent(ctx, q, 2)
		if err != nil {
			continue
		}
		succeeded = true
		for _, m := range candidates {
			if m.ID == "" || seenMsg[m.ID] || len(ev.Matches) >= 5 {
				continue
			}
			if internalInboxReviewInput(m) || isTransientSystemUpdateNotice(m) {
				continue
			}
			if projectID != "" {
				room, rErr := s.projectStudioRepo.GetRoomByID(ctx, m.RoomID)
				if rErr != nil || room == nil || room.ProjectID != projectID {
					continue
				}
			}
			seenMsg[m.ID] = true
			ev.Matches = append(ev.Matches, goalSearchMatch{
				MessageID: m.ID, RoomID: m.RoomID, Snippet: memorySnippet(m.Content, strings.ToLower(q)),
				SourceTaskID: m.SourceTaskID, Query: q,
			})
		}
		if len(ev.Matches) >= 5 {
			break
		}
	}
	if !succeeded {
		return ev
	}
	// Cross-room matches first: evidence from the originating room proves the
	// least. Stable partition keeps newest-first order within each group.
	ordered := make([]goalSearchMatch, 0, len(ev.Matches))
	for _, match := range ev.Matches {
		if match.RoomID != parentRoomID {
			ordered = append(ordered, match)
		}
	}
	for _, match := range ev.Matches {
		if match.RoomID == parentRoomID {
			ordered = append(ordered, match)
		}
	}
	ev.Matches = ordered
	if len(ev.Matches) > 0 {
		ev.Status = "matched"
	} else {
		ev.Status = "no_match"
	}
	return ev
}

// appendGoalSearchEvidence renders the consumed Fase-1 search result onto the
// follow-up child instructions so the worker (and any reviewer) can see the
// exact cross-room evidence the evaluation relied on.
func appendGoalSearchEvidence(instructions string, ev *goalSearchEvidence) string {
	if ev == nil {
		return instructions
	}
	var b strings.Builder
	b.WriteString(instructions)
	fmt.Fprintf(&b, "\n\nInbox search evidence (Fase 1 cross-room search): status=%s queries=[%s]\n", ev.Status, strings.Join(ev.Queries, ", "))
	if ev.Status != "matched" {
		b.WriteString("No matching past conversation was found for this follow-up; proceed from the approved scope above and state that honestly if relevant.\n")
		return strings.TrimSpace(b.String())
	}
	for _, m := range ev.Matches {
		fmt.Fprintf(&b, "- message %s in room %s (query %q): %s\n", m.MessageID, m.RoomID, m.Query, m.Snippet)
		if m.SourceTaskID != "" {
			fmt.Fprintf(&b, "  related task: %s\n", m.SourceTaskID)
		}
	}
	return strings.TrimSpace(b.String())
}
