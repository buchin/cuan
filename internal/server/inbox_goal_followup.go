package server

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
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
	// Structural role detectors. Sensitivity is decided by the roles present
	// in the step's own content — a nominal amount, a payment destination
	// (account/wallet/recipient), a transfer-of-value object, or an identity
	// document/identifier — never by matching one paraphrased verb. The verb
	// regex above is only one signal among these roles, so a novel wording
	// ("cairkan dana", "payout", "reimburse", "upload your ID") still stops
	// fail-closed while an ordinary "send the report" does not.
	goalDestinationTextRe = regexp.MustCompile(`(?i)\b(?:rekening|accounts?|iban|beneficiary|penerima(?:\s+manfaat)?|recipients?|payee|e-?wallet|dompet\s+(?:digital|elektronik)|bank\s+account|account\s+number|nomor\s+rekening)\b|\b\S+@\S+\.\S+`)
	goalTransferNounRe    = regexp.MustCompile(`(?i)\b(?:payouts?|disbursements?|reimbursements?|reimburs(?:e|ed|ing)|remittances?|refunds?|pencairan|penggantian\s+biaya)\b`)
	// Value-of-transfer objects: money nouns plus fee/compensation objects
	// (honor/honorarium/gaji/upah/fee/salary/wage/...) — paying a fee is a
	// transfer of value even when no generic money noun is used.
	goalValueNounRe       = regexp.MustCompile(`(?i)\b(?:money|funds?|cash|dana|uang|nominal|balances?|saldo|amounts?|honorarium|honor|gaji|upah|fees?|compensations?|remunerations?|wages?|salaries|salar(?:y|ies)|allowances?|tunjangan|imbalan|biaya)\b`)
	goalDirectionTextRe   = regexp.MustCompile(`(?i)\b(?:to|ke|kepada|for|untuk|vendor|supplier|contractor|employee|pelanggan|customers?|client|kurir|courier|pemilik|owner|home|konsultan|consultants?|staff|karyawan|worker|pekerja)\b`)
	goalIdentityDocRe     = regexp.MustCompile(`(?i)\b(?:passports?|paspor|ktp|sim|kk|driving\s+licen[cs]e|identity\s+cards?|id\s+cards?|national\s+(?:id|identity|number|identifier)|identity\s+(?:documents?|number|card)|identity|identitas|dokumen\s+(?:diri|identitas)|kartu\s+(?:identitas|tanda\s+penduduk|keluarga)|social\s+security(?:\s+number)?|ssn|nin|nik|tax\s+id|personal\s+data|data\s+pribadi|surat\s+izin\s+mengemudi)\b|\bid\s+(?:number|card|document)\b|\b(?:number|nomor)\s+(?:id|identitas|ktp|nik|passport|paspor|sim)\b`)
	goalIdentityRequestRe = regexp.MustCompile(`(?i)\b(?:request|requested|ask|asked|collect|collected|obtain|upload|submit|provide|send|copy|scan|kumpulkan|minta|meminta|mintakan|unggah|serahkan|kirimkan|salin|salinan|fotokopi|photocopy|lampirkan)\b[^.\n]{0,40}\b(?:id|dokumen|documents?|identitas|identity|kartu|cards?|paspor|passports?|ktp|sim|kk|berkas)\b|\b(?:id|dokumen|identitas|identity|kartu|paspor|ktp|sim|kk)\b[^.\n]{0,40}\b(?:request|requested|collect|upload|submit|provide|kumpulkan|minta|unggah|serahkan|salin|salinan|fotokopi)\b`)
	goalLongDigitsRe      = regexp.MustCompile(`\b\d{12,19}\b`)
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

// goalStepText is the step's own free-text content: title, description and
// completion criteria. Structured fields are checked separately.
func goalStepText(spec inboxGoalFollowup) string {
	return spec.Title + "\n" + spec.Description + "\n" + strings.Join(spec.CompletionCriteria, "\n")
}

// goalTextAmountDigits returns the digit-only nominal amounts stated in the
// step's free text ("Rp150,000" -> "150000"). Currency symbols and thousand
// separators are removed so a structured amount can be compared structurally.
func goalTextAmountDigits(spec inboxGoalFollowup) []string {
	var out []string
	for _, m := range goalAmountTextRe.FindAllString(goalStepText(spec), -1) {
		digits := strings.Map(func(r rune) rune {
			if r >= '0' && r <= '9' {
				return r
			}
			return -1
		}, m)
		if digits != "" {
			out = append(out, digits)
		}
	}
	return out
}

// goalRootVariants returns the affix-normalized forms of one token: the raw
// token, the scope stemmer's form, and forms with Indonesian affixes
// stripped — suffixes (kan/an/nya/i) and prefixes (meng-/mem-/men-/me-/
// di-/ter-/ber-/pe-/pem-/peng-/pen-), including the assimilated-initial
// restorations (mengirim -> kirim, membayar -> bayar, pembayaran -> bayar).
// Sensitivity detection runs on these variants, so an affixed verb
// ("bayarkan", "dibayarkan", "mengirimkan dana") is the same payment root
// as its citation form ("bayar", "kirim") in any wording — the same
// normalization the scope dedup already relies on, instead of a frozen
// word-boundary regex that only matches the uninflected verb.
func goalRootVariants(w string) map[string]bool {
	out := map[string]bool{w: true, goalStemToken(w): true}
	add := func(v string) {
		if len(v) >= 3 {
			out[v] = true
		}
	}
	suffixes := []string{"kan", "nya", "an", "i"}
	stripSuffixes := func() {
		for v := range out {
			for _, suf := range suffixes {
				if strings.HasSuffix(v, suf) && len(v)-len(suf) >= 3 {
					add(strings.TrimSuffix(v, suf))
				}
			}
		}
	}
	stripSuffixes()
	prefixes := []string{"meng", "peng", "mem", "pem", "men", "pen", "ber", "ter", "di", "me", "pe"}
	snapshot := make([]string, 0, len(out))
	for v := range out {
		snapshot = append(snapshot, v)
	}
	for _, v := range snapshot {
		for _, pre := range prefixes {
			if !strings.HasPrefix(v, pre) || len(v)-len(pre) < 3 {
				continue
			}
			rest := v[len(pre):]
			add(rest)
			switch pre {
			case "meng", "peng":
				add("k" + rest)
			case "mem", "pem":
				add("p" + rest)
			case "men", "pen":
				add("t" + rest)
			}
		}
	}
	stripSuffixes()
	// English derivational normalization, iterated: compensate /
	// compensating / compensated / compensation all reduce to the shared
	// root "compens", salaries to "salary", fees to "fee". Trying every
	// suffix (not just the first match) keeps short stems reachable
	// (fees -> fee via -s even though -es leaves too little). The "asi"
	// suffix is the Indonesian loanword nominalization equivalent of
	// -ation: kompensasi -> kompens, remunerasi -> remuner.
	englishSuffixes := []string{"ations", "ation", "ating", "ated", "ates", "ingly", "ing", "edly", "ed", "ies", "es", "ate", "ment", "ness", "tion", "sion", "asi", "s"}
	for iter := 0; iter < 3; iter++ {
		snapshot = snapshot[:0]
		for v := range out {
			snapshot = append(snapshot, v)
		}
		for _, v := range snapshot {
			for _, suf := range englishSuffixes {
				if strings.HasSuffix(v, suf) && len(v)-len(suf) >= 3 {
					add(strings.TrimSuffix(v, suf))
					if suf == "ies" {
						add(strings.TrimSuffix(v, suf) + "y")
					}
				}
			}
		}
	}
	// Indonesian loanword orthography: English c- is spelled k- in
	// Indonesian loans (kompensasi beside compensation). Adding the
	// c-initial variant lets the shared normalized root match in either
	// spelling — kompens -> compens — instead of enumerating each
	// language's whole words separately.
	snapshot = snapshot[:0]
	for v := range out {
		snapshot = append(snapshot, v)
	}
	for _, v := range snapshot {
		if strings.HasPrefix(v, "k") && len(v) >= 3 {
			add("c" + v[1:])
		}
	}
	return out
}

// goalTextHasRoot reports whether any word token in text has an
// affix-normalized variant in roots.
func goalTextHasRoot(text string, roots map[string]bool) bool {
	for _, w := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9')
	}) {
		for variant := range goalRootVariants(w) {
			if roots[variant] {
				return true
			}
		}
	}
	return false
}

var (
	// Concrete payment roots: an affixed/derived form of pay/bayar/lunas
	// in the step content is payment work in any wording;
	// kirim/transfer/cair only count together with a value object (see
	// goalSensitiveCategories), so an ordinary "send the report" never
	// matches through them. The compensation family (compensate/
	// compensation/kompensasi -> compens; remunerate/remuneration/
	// remunerasi -> remuner) is deliberately NOT a strong root here: as
	// a noun it names the compensation object, so it is classified
	// through the report-subordinate-aware main-object compensation
	// class below — "laporan kompensasi ... untuk audit" stays ordinary
	// documentation while "Kompensasi guru ..." as main object stops.
	goalPayRoots      = map[string]bool{"bayar": true, "pay": true, "lunas": true}
	goalTransferRoots = map[string]bool{"kirim": true, "transfer": true, "cair": true, "remit": true}
	// Value-of-transfer roots, matched on affix-normalized token variants
	// rather than word-boundary regex: penggajian carries the gaji root,
	// salaries carries salary, fees carries fee. A generic money root
	// alone is not payment — it needs a transfer verb or a
	// direction/recipient. The compensation subset below is different:
	// it names a transfer owed to a person, so as a phrase's main object
	// it is payment work with no transfer verb, direction, or recipient
	// enumeration required.
	goalValueRoots = map[string]bool{
		"money": true, "fund": true, "cash": true, "dana": true, "uang": true,
		"nominal": true, "balance": true, "saldo": true, "amount": true,
		"honorarium": true, "honor": true, "gaji": true, "upah": true, "fee": true,
		"compens": true, "remuner": true, "wage": true, "salar": true, "salary": true,
		"allowance": true, "tunjangan": true, "imbalan": true, "biaya": true, "payroll": true,
	}
	// Transfer-of-value nouns: payroll is the salary payout itself (like
	// "payout" in the regex above), so it is payment work in any wording,
	// with or without an explicit recipient.
	goalTransferNounRoots = map[string]bool{"payroll": true, "payout": true}
	// Compensation objects: honor/honorarium/gaji/upah and their English
	// equivalents (fee/wage/salary/allowance and the honoraria plural)
	// each name money owed to a person for work — the payment itself,
	// not a container for it like dana/uang/funds. As a phrase's main
	// object (not merely a report's topic modifier) such a token is
	// payment work in any wording, so "Beri honor guru ...", the bare
	// noun phrase "Honor guru ...", and "Give teachers their
	// honorarium" all stop without depending on an enumerated transfer
	// verb (beri/give/...) or recipient (guru/teachers/...) ever
	// appearing. compens/remuner are the normalized roots shared by the
	// English and Indonesian (-asi loanword) spellings, matched through
	// goalRootVariants rather than whole-word lists.
	goalCompensationRoots = map[string]bool{
		"honor": true, "honorarium": true, "honoraria": true, "honourarium": true,
		"gaji": true, "upah": true, "fee": true, "wage": true,
		"salar": true, "salary": true, "allowance": true,
		"tunjangan": true, "imbalan": true, "payroll": true,
		"bonus": true, "insentif": true, "incentive": true,
		"komisi": true, "commission": true, "stipend": true,
		"penghasilan": true, "income": true, "earning": true,
		"compens": true, "remuner": true,
		// Rate-for-service objects: tarif/tariff (Indonesian/English) and
		// rate name the price owed for a service (tarif mengajar, teaching
		// rate), exactly like fee — the main object of such a phrase is
		// the payment itself. "tariff" and "tarif" share the normalized
		// root "tarif"; the double-f spelling is matched explicitly.
		"tarif": true, "tariff": true, "rate": true,
	}
	// Identity document roots, root-matched so affixed forms (simnya,
	// salinan sim) resolve to the document root.
	goalIdentityDocRoots = map[string]bool{
		"sim": true, "ktp": true, "kk": true, "paspor": true, "passport": true,
		"nik": true, "ssn": true, "nin": true, "identitas": true, "identity": true,
	}
	// Personal-data phrase parts: a data/information token next to a
	// person token (diri/pribadi/personal/identitas) is personal data in
	// any wording — "data diri", "data pribadi", "personal data".
	goalPersonalDataRoots = map[string]bool{"data": true, "informasi": true, "information": true, "info": true, "detail": true, "details": true}
	goalPersonRoots       = map[string]bool{"diri": true, "pribadi": true, "personal": true, "identitas": true, "identity": true}
	// Copy/request roots and the identity concepts they can act on. A
	// request root within a few tokens of an identity concept is an
	// identity document request; a copy root near ordinary nouns
	// ("fotokopi laporan") has no identity concept and stays clear.
	goalIdentityRequestRoots = map[string]bool{
		"fotokopi": true, "photocopy": true, "salin": true, "salinan": true,
		"copy": true, "scan": true, "unggah": true, "upload": true, "minta": true,
		"serahkan": true, "lampirkan": true, "kumpul": true, "collect": true,
		"submit": true, "provide": true, "send": true, "kirim": true, "request": true,
	}
	goalIdentityConceptRoots = map[string]bool{
		"sim": true, "ktp": true, "kk": true, "paspor": true, "passport": true,
		"dokumen": true, "identitas": true, "identity": true, "kartu": true, "id": true,
		"berkas": true, "diri": true, "pribadi": true, "personal": true,
		// Credential-document class: a license/permit is an identity
		// credential in any spelling or language (driver license,
		// driving licence, lisensi, surat izin), so a copy/request near
		// any of them is an identity-document request without depending
		// on which specific document type is named.
		"license": true, "licence": true, "lisensi": true, "permit": true, "izin": true,
	}
	// Report head nouns: a value/process concept that only modifies a
	// report ("laporan penggajian", "payroll report") is the report's
	// topic, not the task's main object — creating that report is
	// ordinary documentation work, while the same concept standing as
	// the phrase's main object ("Penggajian guru ...") is payment work.
	goalReportRoots = map[string]bool{"laporan": true, "report": true}
	// Coordinators between a concept and a report head break the
	// modifier relation ("laporan dan penggajian" names two objects).
	goalCoordinatorRoots = map[string]bool{"dan": true, "and": true, "lalu": true, "then": true, "serta": true}
)

// goalTokenHasRoot reports whether one token has an affix-normalized
// variant in roots.
func goalTokenHasRoot(w string, roots map[string]bool) bool {
	for variant := range goalRootVariants(w) {
		if roots[variant] {
			return true
		}
	}
	return false
}

// goalTextHasRootWindow reports whether a token from rootsA and a token
// from rootsB appear within maxDist token positions of each other. This
// is the structural form of the regex windows: fotokopinya (fotokopi
// root) near data diri is a document-copy request even though the regex
// word boundary misses the -nya suffix.
func goalTextHasRootWindow(text string, rootsA, rootsB map[string]bool, maxDist int) bool {
	toks := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9')
	})
	for i, wa := range toks {
		if !goalTokenHasRoot(wa, rootsA) {
			continue
		}
		lo := i - maxDist
		if lo < 0 {
			lo = 0
		}
		hi := i + maxDist
		if hi >= len(toks) {
			hi = len(toks) - 1
		}
		for j := lo; j <= hi; j++ {
			if i != j && goalTokenHasRoot(toks[j], rootsB) {
				return true
			}
		}
	}
	return false
}

// goalTokensOf splits one line of step text into lowercase word tokens.
func goalTokensOf(line string) []string {
	return strings.FieldsFunc(strings.ToLower(line), func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9')
	})
}

// goalIsValueProcessNoun reports whether a token names the transfer
// process itself rather than a bare value object: a transfer-of-value
// noun (payroll/payout) or an Indonesian peN-...-an nominalization of a
// value/pay root (penggajian -> gaji, pengupahan -> upah, pembayaran ->
// bayar). Such a noun is the task's main object in any wording, so it is
// payment work without depending on an enumerated recipient ("guru",
// "konsultan", ...) ever appearing next to it.
func goalIsValueProcessNoun(w string) bool {
	if goalTokenHasRoot(w, goalTransferNounRoots) {
		return true
	}
	core := w
	for _, pre := range []string{"peng", "pem", "pen", "pe"} {
		if strings.HasPrefix(core, pre) && len(core)-len(pre) >= 3 {
			core = core[len(pre):]
			break
		}
	}
	if core == w {
		return false
	}
	// Strip nominalization suffixes (-an/-kan/-nya), checking root
	// membership after every strip: "penggajian" reaches "gaji" after
	// -an, and stripping further would eat the root's final "i".
	for goalValueRoots[core] != true && !goalPayRoots[core] {
		stripped := false
		for _, suf := range []string{"kan", "nya", "an", "i"} {
			if strings.HasSuffix(core, suf) && len(core)-len(suf) >= 3 {
				core = strings.TrimSuffix(core, suf)
				stripped = true
				break
			}
		}
		if !stripped {
			break
		}
	}
	return goalValueRoots[core] || goalPayRoots[core]
}

// Compensation nominalization roots: Indonesian peN-...-an nominals of
// these stems name compensation itself (pendapatan <- dapat, penghasilan
// <- hasil). The bare stem alone is not compensation — dapat also lives
// in "mendapatkan" (to obtain) and "pendapat" (opinion) — so only the
// full peN-...-an nominal shape counts, never the stem in isolation.
var goalCompensationNominalRoots = map[string]bool{"dapat": true, "hasil": true}

// goalIsCompensationNominalization reports whether a token is an
// Indonesian peN-...-an nominalization (optionally ber-prefixed, with an
// optional possessive -nya) of a compensation stem: "pendapatan",
// "pendapatannya", "berpendapatan", "penghasilan". Requiring both the
// peN- prefix and the -an suffix keeps the verb "mendapatkan" and the
// opinion noun "pendapat" clear while the income noun stops.
func goalIsCompensationNominalization(w string) bool {
	core := strings.TrimSuffix(w, "nya")
	if !strings.HasSuffix(core, "an") {
		return false
	}
	if strings.HasPrefix(core, "ber") {
		core = strings.TrimPrefix(core, "ber")
	}
	found := false
	for _, pre := range []string{"peng", "pem", "pen", "pe"} {
		if strings.HasPrefix(core, pre) && len(core)-len(pre) >= 3 {
			core = core[len(pre):]
			found = true
			break
		}
	}
	if !found {
		return false
	}
	core = strings.TrimSuffix(core, "an")
	return goalCompensationNominalRoots[core]
}

// goalReportSubordinate reports whether the token at position i in a line
// only modifies a nearby report head noun instead of being the phrase's
// main object: a report token nearby, with no coordinator or
// pay/transfer verb intervening ("laporan penggajian",
// "payroll monthly report" are subordinate; "laporan dan penggajian"
// and "kirim laporan, lalu bayarkan penggajian" are not). A report head
// that precedes the token introduces its topic phrase ("laporan honor
// guru", "report on teacher honorarium"), so it governs up to four
// positions back; a report head that follows the token only modifies
// it within two positions ("honorarium report", "payroll monthly
// report"), which keeps a later report mention from clearing a payment
// phrase that merely ends near one.
func goalReportSubordinate(toks []string, i int) bool {
	for j := i - 4; j <= i+2; j++ {
		if j < 0 || j >= len(toks) || j == i || !goalTokenHasRoot(toks[j], goalReportRoots) {
			continue
		}
		lo, hi := i, j
		if lo > hi {
			lo, hi = hi, lo
		}
		subordinate := true
		for k := lo + 1; k < hi; k++ {
			if goalTokenHasRoot(toks[k], goalCoordinatorRoots) ||
				goalTokenHasRoot(toks[k], goalPayRoots) ||
				goalTokenHasRoot(toks[k], goalTransferRoots) {
				subordinate = false
				break
			}
		}
		if subordinate {
			return true
		}
	}
	return false
}

func goalDigitsOnly(v string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, v)
}

// goalSensitiveCategories classifies the step's own content into every
// sensitive category whose structural roles are present, independently per
// category (a step can be both payment and identity content). Detection is
// role-based: a nominal amount, a payment destination, a transfer-of-value
// process noun or compensation object as the phrase's main object (a bare
// generic value object needs a transfer verb or direction in its line), or
// an identity document /
// identifier / document request makes the category present in any wording.
// A sensitive concept that only modifies a report head is the report's
// topic, not the main object, and does not by itself classify the step.
// It is a cross-check against the declared action_category, never a
// clearance: structured specifics are still required for a sensitive step,
// and a mismatch stops creation (see goalContentCategoryMismatch).
func goalSensitiveCategories(spec inboxGoalFollowup) map[string]bool {
	text := goalStepText(spec)
	cats := map[string]bool{}
	// Strong payment signals are wording-independent: a nominal amount,
	// a destination, a payment verb/noun phrase, or a pay root anywhere
	// in the content. Value-object signals are then evaluated per
	// occurrence against the phrase's main object: a value/process noun
	// counts only when it is not merely the topic modifier of a report
	// head, so "Penggajian guru sekolah bulan ini" and "Process payroll
	// for teachers" stop as payment regardless of recipient, while
	// "Buat laporan penggajian untuk audit internal" (main object:
	// laporan) stays ordinary documentation work.
	payment := goalAmountTextRe.MatchString(text) || goalDestinationTextRe.MatchString(text) ||
		goalTransferNounRe.MatchString(text) || goalPaymentTextRe.MatchString(text) ||
		goalTextHasRoot(text, goalPayRoots)
	if !payment {
		for _, line := range strings.Split(text, "\n") {
			toks := goalTokensOf(line)
			if len(toks) == 0 {
				continue
			}
			lineHasTransfer := false
			for _, w := range toks {
				if goalTokenHasRoot(w, goalTransferRoots) {
					lineHasTransfer = true
					break
				}
			}
			hasDirection := goalDirectionTextRe.MatchString(line)
			for i, w := range toks {
				if goalReportSubordinate(toks, i) {
					continue
				}
				if goalIsValueProcessNoun(w) {
					payment = true
					break
				}
				// A compensation object (honor/gaji/salary/...) as the
				// phrase's main object names the transfer itself, so it
				// needs neither an enumerated transfer verb nor a
				// direction/recipient in its line — the classification
				// rests on the value object, not on the wording around
				// it. (A report-subordinate occurrence was skipped
				// above, so "laporan honor ..." stays ordinary.)
				if goalTokenHasRoot(w, goalCompensationRoots) {
					payment = true
					break
				}
				// A compensation nominalization (pendapatan) names the
				// income/compensation object itself, so it counts like
				// a compensation root — but only in its full peN-...-an
				// nominal shape, never as the bare dapat stem.
				if goalIsCompensationNominalization(w) {
					payment = true
					break
				}
				// A bare generic value object needs a transfer verb or
				// a direction in its own line; a process noun (above)
				// and a compensation object (above that) need neither,
				// because they already name the transfer.
				if goalTokenHasRoot(w, goalValueRoots) && (hasDirection || lineHasTransfer) {
					payment = true
					break
				}
			}
			if payment {
				break
			}
		}
	}
	if payment {
		cats[goalCategoryPayment] = true
	}
	if goalIdentityTextRe.MatchString(text) || goalIdentityDocRe.MatchString(text) ||
		goalIdentityRequestRe.MatchString(text) || goalLongDigitsRe.MatchString(text) ||
		goalTextHasRoot(text, goalIdentityDocRoots) ||
		goalTextHasRootWindow(text, goalPersonalDataRoots, goalPersonRoots, 2) ||
		goalTextHasRootWindow(text, goalIdentityRequestRoots, goalIdentityConceptRoots, 6) {
		cats[goalCategoryIdentity] = true
	}
	if goalProductTextRe.MatchString(text) {
		cats[goalCategoryProduct] = true
	}
	return cats
}

// goalLegacyTextCategory only labels a stop for the PO message when a
// follow-up carries no structured declaration at all. It never clears a step.
func goalLegacyTextCategory(spec inboxGoalFollowup) string {
	cats := goalSensitiveCategories(spec)
	for _, cat := range []string{goalCategoryIdentity, goalCategoryPayment, goalCategoryProduct} {
		if cats[cat] {
			return cat
		}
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
	cats := goalSensitiveCategories(spec)
	for _, cat := range []string{goalCategoryPayment, goalCategoryIdentity, goalCategoryProduct} {
		if cats[cat] && cat != declared {
			return cat, "follow-up declares " + declared + " but its content indicates " + cat + " work; a PO decision is required before Cuan creates it", true
		}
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
		// The structured amount must match the nominal stated in the step's
		// own content when one is stated; a different amount in prose is a
		// different payment than the one in the approved mandate.
		if textAmounts := goalTextAmountDigits(spec); len(textAmounts) > 0 {
			structured := goalDigitsOnly(amount)
			matched := false
			for _, stated := range textAmounts {
				if strings.TrimLeft(stated, "0") == strings.TrimLeft(structured, "0") && stated != "" {
					matched = true
				}
			}
			if !matched {
				return goalCategoryPayment, "follow-up declares payment whose structured amount does not match the nominal stated in its content; a PO decision is required before Cuan creates it", true
			}
		}
		return goalContentCategoryMismatch(goalCategoryPayment, spec)
	case goalCategoryIdentity:
		if !goalValidIdentityRef(spec.IdentityRef) {
			return goalCategoryIdentity, "follow-up declares identity work without a concrete identity_ref document identifier; a PO decision is required before Cuan creates it", true
		}
		// Likewise, when the content states an identifier number, the
		// structured identity_ref must be that stated identifier.
		if stated := goalLongDigitsRe.FindAllString(goalStepText(spec), -1); len(stated) > 0 {
			refDigits := goalDigitsOnly(spec.IdentityRef)
			matched := false
			for _, s := range stated {
				if s == refDigits {
					matched = true
				}
			}
			if !matched {
				return goalCategoryIdentity, "follow-up declares identity work whose structured identity_ref does not match the identifier stated in its content; a PO decision is required before Cuan creates it", true
			}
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
	// Medium qualifiers: what a retrieval/fetch acts on, not its topic.
	// "Tebar MCP data retrieval" is about Tebar MCP; "data" (or
	// info/information/informasi) never changes the scope, while a real
	// topic token (billing, distribution, ...) still does.
	"data": true, "info": true, "information": true, "informasi": true,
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

// goalStemToken is a light morphological stemmer (EN suffixes, ID
// prefix/suffix pairs) so inflected forms of one concept — searching,
// retrieves, pencarian, fetching — land on one token without listing every
// inflection. It is deliberately conservative: short remainders keep the raw
// token, and generic/synonym handling runs before stemming in the pipeline.
func goalStemToken(w string) string {
	if len(w) < 5 {
		return w
	}
	stem := w
	// Derivational normalization first: verify/verification/verifikasi share
	// the root "verif"; validate/validation/validasi share "valid".
	if strings.HasSuffix(stem, "ify") && len(stem) > 5 {
		stem = stem[:len(stem)-1]
	}
	for _, suf := range []string{"ifikasi", "ication", "ification", "ation", "nya", "kan", "ing", "edly", "ed", "ies", "es", "an", "tion", "sion", "ment", "ness", "ate", "al", "ly", "i", "s"} {
		if strings.HasSuffix(stem, suf) && len(stem)-len(suf) >= 3 {
			stem = strings.TrimSuffix(stem, suf)
			break
		}
	}
	for _, pre := range []string{"meng", "peng", "mem", "pen", "ber", "ter", "pe", "me"} {
		if strings.HasPrefix(stem, pre) && len(stem)-len(pre) >= 3 {
			stem = strings.TrimPrefix(stem, pre)
			break
		}
	}
	if len(stem) < 3 {
		return w
	}
	return stem
}

// goalTokenFamily classifies a canonical token into an action family by its
// concept, not by an enumerated paraphrase: information-retrieval stems
// (search/retriev/fetch/cari/telusur/temu/ambil...) form the search family,
// distribution stems form theirs. Tokens outside every family are topic
// tokens — they carry the scope identity. The family sets are stem-based, so
// inflections are covered by the stemmer above rather than new list entries.
var goalTokenFamilies = map[string]string{
	"search": "search", "retriev": "search", "lookup": "search", "find": "search",
	"locat": "search", "discover": "search", "query": "search", "queri": "search",
	"fetch": "search", "brows": "search", "explor": "search", "cari": "search",
	"telusur": "search", "temu": "search", "ambil": "search", "grab": "search", "seek": "search",
	"distribut": "distribution", "distribution": "distribution", "deploy": "distribution",
	"sebar": "distribution", "bagi": "distribution", "share": "distribution",
}

func goalTokenFamily(token string) string {
	if fam, ok := goalTokenFamilies[token]; ok {
		return fam
	}
	return goalTokenFamilies[goalStemToken(token)]
}

// goalScopeGenericStems holds the stemmed form of every generic scope token,
// so derivational variants (verification, checked, validation) are recognized
// as the same generic process verb as their base form (verify, check,
// validate) after stemming.
var goalScopeGenericStems = func() map[string]bool {
	out := map[string]bool{}
	for tok := range goalScopeGenericTokens {
		out[tok] = true
		out[goalStemToken(tok)] = true
	}
	return out
}()

func goalScopeTokenGeneric(w string) bool {
	return goalScopeGenericTokens[w] || goalScopeGenericStems[goalStemToken(w)]
}

func goalDistinctiveTokens(title string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.FieldsFunc(strings.ToLower(title), func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9')
	}) {
		if canonical, ok := goalScopeSynonyms[w]; ok {
			w = canonical
		} else {
			w = goalStemToken(w)
			if canonical, ok := goalScopeSynonyms[w]; ok {
				w = canonical
			}
		}
		if len(w) < 2 || goalScopeTokenGeneric(w) {
			continue
		}
		out[w] = true
	}
	return out
}

// goalTokenTrigramJaccard is a character-level similarity for cognate token
// variants across languages (distribution/distribusi, konfigurasi/
// configuration) that no stemmer equates.
func goalTokenTrigramJaccard(a, b string) float64 {
	grams := func(s string) map[string]bool {
		runes := []rune(s)
		out := map[string]bool{}
		for i := 0; i+2 < len(runes); i++ {
			out[string(runes[i:i+3])] = true
		}
		return out
	}
	ga, gb := grams(a), grams(b)
	if len(ga) == 0 || len(gb) == 0 {
		return 0
	}
	shared := 0
	for g := range ga {
		if gb[g] {
			shared++
		}
	}
	union := len(ga) + len(gb) - shared
	if union == 0 {
		return 0
	}
	return float64(shared) / float64(union)
}

// goalAlignTokens greedily aligns two token sets: exact matches first, then
// fuzzy cognate matches (both tokens at least 5 runes, trigram Jaccard
// >= 0.5). Deterministic order; returns matched counts per side (each match
// pairs one token from each side).
func goalAlignTokens(a, b map[string]bool) (matchedA, matchedB int) {
	usedB := map[string]bool{}
	for tok := range a {
		if b[tok] {
			usedB[tok] = true
			matchedA++
			matchedB++
		}
	}
	keysA := make([]string, 0, len(a))
	for tok := range a {
		keysA = append(keysA, tok)
	}
	sort.Strings(keysA)
	keysB := make([]string, 0, len(b))
	for tok := range b {
		keysB = append(keysB, tok)
	}
	sort.Strings(keysB)
	for _, ta := range keysA {
		if b[ta] {
			continue
		}
		best, bestScore := "", 0.0
		for _, tb := range keysB {
			if usedB[tb] || b[ta] {
				continue
			}
			if len([]rune(ta)) < 5 || len([]rune(tb)) < 5 {
				continue
			}
			if score := goalTokenTrigramJaccard(ta, tb); score > bestScore {
				best, bestScore = tb, score
			}
		}
		if best != "" && bestScore >= 0.5 {
			usedB[best] = true
			matchedA++
			matchedB++
		}
	}
	return matchedA, matchedB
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
// task title describe the same scope. Scope decomposes into topic tokens
// (what the work is about) and action-family tokens (the kind of process:
// information retrieval, distribution, ...). Two titles share a scope when
// their topic tokens match and their action families are compatible — so a
// "retrieval" paraphrase of a "search" task is the same scope, while a
// "distribution" task on the same topic is not — or when the aligned
// distinctive sets mostly contain each other (at least two shared tokens
// covering >=75% of the smaller set). A single shared topic word is never
// enough, and different topics are never merged by the decomposition rule
// because their topic tokens differ.
func goalTitlesSameScope(wantTitle, otherTitle string) bool {
	if normalizeGoalScopeTitle(wantTitle) == normalizeGoalScopeTitle(otherTitle) {
		return true
	}
	want, other := goalDistinctiveTokens(wantTitle), goalDistinctiveTokens(otherTitle)
	if len(want) == 0 || len(other) == 0 {
		return false
	}
	sharedA, sharedB := goalAlignTokens(want, other)
	if sharedA == len(want) && sharedB == len(other) {
		return true
	}
	topicOf := func(set map[string]bool) map[string]bool {
		out := map[string]bool{}
		for tok := range set {
			if goalTokenFamily(tok) == "" {
				out[tok] = true
			}
		}
		return out
	}
	familiesOf := func(set map[string]bool) map[string]bool {
		out := map[string]bool{}
		for tok := range set {
			if fam := goalTokenFamily(tok); fam != "" {
				out[fam] = true
			}
		}
		return out
	}
	wantTopics, otherTopics := topicOf(want), topicOf(other)
	if len(wantTopics) > 0 && len(wantTopics) == len(otherTopics) {
		topicMatchedA, topicMatchedB := goalAlignTokens(wantTopics, otherTopics)
		if topicMatchedA == len(wantTopics) && topicMatchedB == len(otherTopics) {
			wantFams, otherFams := familiesOf(want), familiesOf(other)
			compatible := len(wantFams) == 0 || len(otherFams) == 0
			for fam := range wantFams {
				if otherFams[fam] {
					compatible = true
				}
			}
			if compatible {
				return true
			}
		}
	}
	smaller := len(want)
	if len(other) < smaller {
		smaller = len(other)
	}
	shared := sharedA
	if sharedB < shared {
		shared = sharedB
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
