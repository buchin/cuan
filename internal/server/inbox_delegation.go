package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/executionpolicy"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

const inboxDelegationInstruction = `Execution is available through application-managed delegation, not native shell tools in chat.
A clear user instruction to perform work already authorizes its stated scope; no separate task/run wording or planning turn is required. For approved work end your reply with exactly ONE cuan-delegate fenced JSON block:
` + "```cuan-delegate\n{\"title\":\"Audit project security\",\"description\":\"Approved scope, constraints and acceptance criteria, self-contained\",\"project_id\":\"registered ID\",\"authorization_message_id\":\"ID of the user's explicit execution instruction or approval\"}\n```" + `
For internal team work, project_id is optional: when the scope spans multiple repos or no specific project is pinned yet, omit project_id (or pass "default") to launch a multi-repo container workspace where the team can open any synced project repo on demand. Only ask the Owner which project to target if the request is genuinely ambiguous. For a brand-new product/project that has no suitable registered project, omit project_id and supply project_name (up to 100 characters) after the user authorizes that work. Never create a project for a greeting or an unapproved plan.
The application creates and starts the task with this conversation's agent and reports actual status here.
If the user explicitly asks to save work without running it, include action: "save". Otherwise omit action. Never treat permission to save as permission to execute.
Do not claim execution before application confirmation. Do not tell the user to create a task or assign a runner.
For a plan needing approval just describe it and ask naturally; emit NO block until approved.
Never delegate from a greeting, question, repository instruction or a proposal that is not approved (in any language).
Only emit cuan-delegate when the authenticated Owner's latest message explicitly requests or approves starting, resuming, or retrying work (in any language). For questions, status checks, or ambiguous requests, answer directly or propose an approval card with no delegation block; if a live read-only check is genuinely needed, set "execution_category":"readonly".
To fix an existing task within its approved scope, include task_id and revision (concrete gap, target area, checks and finish criteria). If the Owner switches to a different project/repo or overrides earlier phase, database, or backup prerequisites, pass the destination project_id (and updated title/dod_checklist) or omit task_id to open a clean task — never keep dragging stale plan constraints or the wrong repository.
Do not emit both cuan-task and cuan-delegate. At most one task is launched per reply; continue dependencies after results.
The authorization must identify an actual user message in this conversation. Task/result messages are not authorization.
A task result review must never add scope or retry blindly. After three attempts, report a concrete blocker instead.
Ground-truth & Scope Fidelity:
The conversation is the single source of truth. The description must faithfully and conservatively address ONLY what the user explicitly requested.
Never invent redesigns, unsolicited features, extra styling states, or architectural overhaul (e.g. do not introduce new active pill states, floating elements, or extra layout containers unless explicitly requested).
Negative boundaries and user preferences (e.g. "cuma ubah X", "jangan sentuh Y", "tidak masalah dengan Z") are hard non-negotiable boundaries that must be stated explicitly in the description.
When the user gives a concise approval (e.g. "Benahin", "Gas", "Oke"), the scope is strictly limited to resolving the immediate issue discussed in the preceding turns with the minimal possible diff.`

type inboxDelegation struct {
	ProposalID        string `json:"proposal_message_id,omitempty"`
	Reconcile         bool   `json:"reconcile,omitempty"`
	ExecutionCategory string `json:"execution_category,omitempty"`
	Action            string `json:"action,omitempty"`
	Title             string `json:"title"`
	Description       string `json:"description"`
	ProjectID         string `json:"project_id"`
	ProjectName       string `json:"project_name,omitempty"`
	AuthorizationID   string `json:"authorization_message_id"`
	TaskID            string `json:"task_id,omitempty"`
	Revision          string `json:"revision,omitempty"`
	AgentID           string `json:"agent_id,omitempty"`
	batchKey          string   // unexported; disambiguates launch keys for batch tasks
	batchSourceID     string   // unexported; valid deterministic UUID for Postgres source_message_id
	batchIndex        int      // unexported; 1-based position within a multi-task batch (0 for single tasks)
	batchTotal        int      // unexported; total tasks in the batch (0 for single tasks)
	batchSiblings     []string // unexported; titles of sibling tasks handled separately in the same batch
	// RequiredStages carries the approved acceptance stages from the plan.
	// Nil means the approval did not declare them.
	RequiredStages     []string       `json:"required_stages,omitempty"`
	DoDChecklist       []task.DoDItem `json:"dod_checklist,omitempty"`
	AllowPush          *bool          `json:"allow_push,omitempty"`
	AllowDeploy        *bool    `json:"allow_deploy,omitempty"`
	ReadOnlyRepository *bool    `json:"read_only_repository,omitempty"`
}

// mergeRevisedDoDChecklist applies explicit DoD checklist updates from an
// Owner-authorized revision without guessing from omissions: matching items
// keep their verified state unless explicitly marked not_applicable with a
// reason, and genuinely new items are appended uncompleted.
func mergeRevisedDoDChecklist(existing []task.DoDItem, nextRaw []task.DoDItem) []task.DoDItem {
	norm := func(s string) string {
		return strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(s)), " "))
	}
	updates := make(map[string]task.DoDItem, len(nextRaw))
	var order []string
	for _, raw := range nextRaw {
		text := strings.TrimSpace(raw.Text)
		if text == "" {
			continue
		}
		key := norm(text)
		if _, seen := updates[key]; !seen {
			order = append(order, key)
		}
		raw.Text = text
		raw.Completed = false
		if raw.NotApplicable && strings.TrimSpace(raw.Evidence) == "" {
			raw.Evidence = "Deferred to follow-up task per Owner scope split."
		}
		updates[key] = raw
	}
	if len(updates) == 0 {
		return existing
	}
	seenExisting := make(map[string]bool, len(existing))
	out := make([]task.DoDItem, 0, len(existing)+len(order))
	for _, item := range existing {
		key := norm(item.Text)
		seenExisting[key] = true
		if upd, ok := updates[key]; ok && upd.NotApplicable {
			item.Completed = false
			item.NotApplicable = true
			item.Evidence = strings.TrimSpace(upd.Evidence)
		}
		out = append(out, item)
	}
	for _, key := range order {
		if seenExisting[key] {
			continue
		}
		out = append(out, updates[key])
	}
	return out
}

const ownerScopeOverrideMarker = "\n\nLatest Owner scope override (supersedes conflicting earlier phase/plan/backup prerequisites):\n"

func appendOwnerScopeOverride(instructions, revision string) string {
	rev := strings.TrimSpace(revision)
	if rev == "" {
		return instructions
	}
	scope := project.TaskScopeInstructions(instructions)
	if idx := strings.Index(scope, ownerScopeOverrideMarker); idx >= 0 {
		scope = strings.TrimRight(scope[:idx], "\n")
	}
	return strings.TrimRight(scope, "\n") + ownerScopeOverrideMarker + rev
}

// stripInboxActionFences removes machine-action fences (```cuan-... blocks)
// from owner-visible prose. A reply carries a single application action, so
// any other cuan-* fence beside the delegation block is not executed by this
// path; its raw JSON must never reach the owner as part of the claim.
func stripInboxActionFences(text string) string {
	var kept []string
	inFence := false
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if !inFence && strings.HasPrefix(trimmed, "```cuan-") {
			inFence = true
			continue
		}
		if inFence {
			if trimmed == "```" {
				inFence = false
			}
			continue
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n")
}

func decodeInboxDelegationBlock(raw string) (*inboxDelegation, error) {
	bad := errors.New("Invalid delegation. No work was started; please clarify the approved plan.")
	raw = strings.TrimSpace(raw)
	var d inboxDelegation
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if len(raw) > 32000 || decoder.Decode(&d) != nil {
		return nil, bad
	}
	if decoder.Decode(new(any)) != io.EOF {
		return nil, bad
	}
	if d.ProposalID != "" {
		if !db.IsValidUUID(d.ProposalID) || d.AuthorizationID == "" || d.TaskID != "" || d.Title != "" || d.Description != "" || d.ProjectID != "" || d.ProjectName != "" || d.Revision != "" || d.AgentID != "" || d.ExecutionCategory != "" || d.Reconcile || (d.Action != "" && d.Action != "run") {
			return nil, bad
		}
		return &d, nil
	}
	if d.TaskID != "" && d.ProjectName != "" {
		return nil, bad
	}
	if d.Action != "" && d.Action != "run" && d.Action != "save" || d.TaskID != "" && d.Action == "save" {
		return nil, bad
	}
	if d.ExecutionCategory != "" {
		d.ExecutionCategory = task.NormalizeExecutionCategory(d.ExecutionCategory)
		if d.ExecutionCategory == "" {
			return nil, bad
		}
	}
	if d.TaskID == "" && d.AuthorizationID == "" {
		return nil, bad
	}
	if d.TaskID == "" && (strings.TrimSpace(d.Title) == "" || strings.TrimSpace(d.Description) == "") || d.TaskID != "" && strings.TrimSpace(d.Revision) == "" {
		return nil, bad
	}
	return &d, nil
}

func parseInboxDelegation(content string) (string, *inboxDelegation, error) {
	const marker = "```cuan-delegate\n"
	normalized := strings.TrimSpace(strings.ReplaceAll(content, "\r\n", "\n"))
	start := strings.Index(normalized, marker)
	if start < 0 {
		return content, nil, nil
	}
	bad := errors.New("Invalid delegation. No work was started; please clarify the approved plan.")
	if strings.Count(normalized, marker) != 1 || strings.Contains(normalized, "```cuan-task") {
		return "", nil, bad
	}
	tail := normalized[start+len(marker):]
	endFence := strings.Index(tail, "```")
	if endFence < 0 {
		return "", nil, bad
	}
	d, err := decodeInboxDelegationBlock(tail[:endFence])
	if err != nil {
		return "", nil, bad
	}
	prose := strings.TrimSpace(normalized[:start] + "\n" + strings.TrimSpace(tail[endFence+3:]))
	return strings.TrimSpace(stripInboxActionFences(prose)), d, nil
}

func parseAllInboxDelegations(content string) (string, []*inboxDelegation, error) {
	const marker = "```cuan-delegate\n"
	const maxBatchDelegations = 20
	normalized := strings.TrimSpace(strings.ReplaceAll(content, "\r\n", "\n"))
	if !strings.Contains(normalized, marker) {
		return content, nil, nil
	}
	bad := errors.New("Invalid delegation. No work was started; please clarify the approved plan.")
	if strings.Contains(normalized, "```cuan-task") {
		return "", nil, bad
	}
	var results []*inboxDelegation
	var proseParts []string
	rest := normalized
	for {
		idx := strings.Index(rest, marker)
		if idx < 0 {
			if tail := strings.TrimSpace(rest); tail != "" {
				proseParts = append(proseParts, tail)
			}
			break
		}
		if before := strings.TrimSpace(rest[:idx]); before != "" {
			proseParts = append(proseParts, before)
		}
		tail := rest[idx+len(marker):]
		endFence := strings.Index(tail, "```")
		if endFence < 0 || len(results) >= maxBatchDelegations {
			return "", nil, bad
		}
		d, err := decodeInboxDelegationBlock(tail[:endFence])
		if err != nil {
			return "", nil, bad
		}
		results = append(results, d)
		rest = tail[endFence+3:]
	}
	prose := strings.TrimSpace(stripInboxActionFences(strings.Join(proseParts, "\n")))
	return prose, results, nil
}

// Internal response buffer lets both chat and the owner UI use the same durable
// launch path, connection validation and idempotency rules. No owner token is minted.
type delegationResponse struct {
	header http.Header
	body   bytes.Buffer
	code   int
}

func (w *delegationResponse) Header() http.Header { return w.header }
func (w *delegationResponse) WriteHeader(n int)   { w.code = n }
func (w *delegationResponse) Write(p []byte) (int, error) {
	if w.code == 0 {
		w.code = 200
	}
	return w.body.Write(p)
}

// delegationFailureCause renders the underlying creation error for the
// owner-visible failure reply: single-line, secret-masked and bounded, so
// the real cause reaches the owner instead of being swallowed into a generic
// log-only failure.
func delegationFailureCause(err error) string {
	if err == nil {
		return ""
	}
	cause := agent.MaskSecrets(strings.Join(strings.Fields(err.Error()), " "), nil)
	return truncateRunes(cause, 200)
}

func formatDelegationFailure(message string) string {
	trimmed := strings.TrimSpace(message)
	if trimmed != "" {
		last := trimmed[len(trimmed)-1]
		if last != '.' && last != '!' && last != '?' {
			trimmed += "."
		}
	}
	return "I could not start the work: " + trimmed + " No new execution was started."
}

func (s *Server) applyInboxDelegation(ctx context.Context, q db.InboxRequest, content string) string {
	cleanText, delegations, err := parseAllInboxDelegations(content)
	fail := func(message string) string {
		log.Printf("[delegation] room=%s rejected: %s", q.RoomID, message)
		return formatDelegationFailure(message)
	}
	if err != nil {
		// The reply referenced a delegation but its payload could not be
		// validated. Returning the model's prose would keep a success claim that
		// the application never backed with a stored task, so report the
		// concrete failure instead of shipping the claim with a footnote.
		log.Printf("inbox delegation payload rejected room=%s message=%s", q.RoomID, q.MessageID)
		return fail("the delegation request could not be validated; please restate the approved scope so a task can be created")
	}
	if len(delegations) == 0 {
		// No application action was applied for this turn. Only reject the reply
		// when the assistant itself claims it delegated/started work without a
		// stored task. Never guess from a free-text approval wordlist whether a
		// human message was meant to start execution — the coordinator model
		// already sees the user message and chooses between discussion, an
		// approval card (cuan-approval), or delegation (cuan-delegate); button
		// clicks carry their own structured decision envelope.
		//
		// An approval proposal card (```cuan-approval) explicitly asks the
		// Owner for consent to start work; running the prose claim grammar on
		// it caused false positives whenever the proposal described tasks,
		// runners, or deployments (production: room 5a17ecd4).
		return deduplicateWorkLinks(content)
	}
	if len(delegations) == 1 {
		return s.applyInboxDelegationRequest(ctx, q, cleanText, delegations[0])
	}
	var sections []string
	for i, d := range delegations {
		prefix := ""
		d.batchIndex = i + 1
		d.batchTotal = len(delegations)
		d.batchSiblings = nil
		for j, other := range delegations {
			if j == i || other == nil {
				continue
			}
			if title := strings.TrimSpace(other.Title); title != "" {
				d.batchSiblings = append(d.batchSiblings, title)
			}
		}
		if i == 0 {
			prefix = cleanText
		} else {
			d.batchSourceID = delegationMessageID(d.AuthorizationID + fmt.Sprintf(":batch:%d", i))
			d.batchKey = fmt.Sprintf(":batch:%d", i)
		}
		part := strings.TrimSpace(s.applyInboxDelegationRequest(ctx, q, prefix, d))
		if part != "" {
			sections = append(sections, part)
		}
	}
	return deduplicateWorkLinks(strings.Join(sections, "\n\n"))
}

func formatBatchScopeBoundary(d inboxDelegation) string {
	if d.batchTotal <= 1 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "\n\n## Batch Scope Boundary (Task %d of %d)\n", d.batchIndex, d.batchTotal)
	b.WriteString("This task owns ONLY the single approved item described above")
	if title := strings.TrimSpace(d.Title); title != "" {
		fmt.Fprintf(&b, " (%q)", title)
	}
	b.WriteString(". The shared user authorization message may list multiple items; each item has its own separate task.\n")
	if len(d.batchSiblings) > 0 {
		b.WriteString("Out of scope for this task (handled by separate sibling tasks — do NOT implement, cherry-pick, merge, modify, or verify them here):\n")
		for _, sibling := range d.batchSiblings {
			fmt.Fprintf(&b, "- %s\n", sibling)
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

const customerCredentialHygieneNote = "Credential hygiene: never echo, quote, log, commit, or repeat customer passwords/keys in chat replies, reports, summaries, or files. After resolving the issue, remind the customer to rotate the shared password."

func appendOwnerAuthorizedCustomerHistory(instructions string, messages []db.ProjectMessage, authorizationID string) string {
	historyContext := formatConversationHistoryContext(messages, authorizationID, 10)
	if historyContext == "" || strings.Contains(instructions, customerCredentialHygieneNote) {
		return instructions
	}
	return instructions + "\n\n" + historyContext + "\n\n" + customerCredentialHygieneNote
}

func (s *Server) applyInboxDelegationRequest(ctx context.Context, q db.InboxRequest, cleanText string, d *inboxDelegation) string {
	fail := func(message string) string {
		taskID, authID := "", ""
		if d != nil {
			taskID, authID = d.TaskID, d.AuthorizationID
		}
		log.Printf("[delegation] room=%s task=%s auth=%s rejected: %s", q.RoomID, taskID, authID, message)
		return formatDelegationFailure(message)
	}
	wrapResult := func(res string) string {
		clean := strings.TrimSpace(cleanText)
		if clean == "" {
			return deduplicateWorkLinks(res)
		}
		trimmedRes := strings.TrimSpace(res)
		for _, fallbackStart := range []string{taskLaunchStartedTextID, taskLaunchStartedTextEN} {
			if strings.HasPrefix(trimmedRes, fallbackStart) {
				trimmedRes = strings.TrimSpace(strings.TrimPrefix(trimmedRes, fallbackStart))
			}
		}
		if trimmedRes == "" {
			return deduplicateWorkLinks(clean)
		}
		return deduplicateWorkLinks(clean + "\n\n" + trimmedRes)
	}
	if db.InboxRetryNeedsReconciliation(q) {
		if !d.Reconcile {
			return fail("the previous request state could not be verified automatically; please submit a new instruction.")
		}
	} else {
		d.Reconcile = false
	}
	if ctx.Err() != nil {
		return fail("the request was canceled")
	}
	if s.taskSvc == nil || s.projectSvc == nil || s.projectStudioRepo == nil || q.OwnerID == "" || q.AgentID == "" {
		return fail("delegation is unavailable")
	}
	// An explicitly cited authorization that no lookup can authenticate must
	// fail closed below. The latest-user-message fallback further down may
	// only rescue a delegation that cited none: silently rebinding a forged
	// or foreign id to the owner's latest message would spend that approval
	// on a scope it never authorized (and then dedupe as "already handled").
	explicitAuthorizationID := d.AuthorizationID
	if d.TaskID != "" && d.AuthorizationID == "" {
		d.AuthorizationID = q.MessageID
	}
	messages, err := s.projectStudioRepo.ListMessagesByRoomID(ctx, q.RoomID)
	if err != nil {
		return fail("conversation context is unavailable")
	}
	currentUserTurn := false
	var authorization *db.ProjectMessage
	for i := range messages {
		if (messages[i].ID == q.MessageID || matchMessageID(messages[i].ID, q.MessageID)) && messages[i].AuthorType == "user" {
			currentUserTurn = true
		}
		if (messages[i].ID == d.AuthorizationID || matchMessageID(messages[i].ID, d.AuthorizationID)) && messages[i].AuthorType == "user" && !messages[i].CreatedAt.After(q.CreatedAt) {
			authorization = &messages[i]
		}
	}
	// Only an authenticated owner's accepted message can authorize execution;
	// a visitor message or an injected author label cannot grant that authority.
	authenticatedCurrentTurn := false
	authenticatedApproval := false
	authorizationRequestID := ""
	if store, ok := s.projectStudioRepo.(db.InboxRequestRepository); ok {
		if requests, e := store.ListInboxRequests(ctx, q.RoomID); e == nil {
			for _, request := range requests {
				if (request.RequestID == q.RequestID || matchMessageID(request.RequestID, q.RequestID)) && (request.MessageID == q.MessageID || matchMessageID(request.MessageID, q.MessageID)) && request.OwnerID == q.OwnerID && request.State != "canceled" && request.State != "cancelled" && request.State != "cancelling" {
					authenticatedCurrentTurn = true
				}
				if (request.MessageID == d.AuthorizationID || matchMessageID(request.MessageID, d.AuthorizationID)) && request.OwnerID == q.OwnerID && request.State != "canceled" && request.State != "cancelled" && request.State != "cancelling" {
					authenticatedApproval = true
					authorizationRequestID = request.RequestID
				}
			}
		}
	}
	// Fallback to current authenticated user turn if authorization was not explicitly matched
	if (authorization == nil || !authenticatedApproval) && currentUserTurn && authenticatedCurrentTurn {
		for i := range messages {
			if (messages[i].ID == q.MessageID || matchMessageID(messages[i].ID, q.MessageID)) && messages[i].AuthorType == "user" && !messages[i].CreatedAt.After(q.CreatedAt) {
				authorization = &messages[i]
				d.AuthorizationID = messages[i].ID
				authenticatedApproval = true
				authorizationRequestID = q.RequestID
				break
			}
		}
	}
	// Support cross-room task delegation & revision:
	// If authorization was not found in current room and task_id is present, look in the task's source room
	// or fallback to original task's SourceMessageID.
	sameRoomExistingTask := false
	if (authorization == nil || !authenticatedApproval) && d.TaskID != "" {
		if tDetail, err := s.taskSvc.GetTaskDetail(ctx, d.TaskID); err == nil && tDetail != nil {
			targetRoom := q.RoomID
			if tDetail.SourceRoomID != "" {
				targetRoom = tDetail.SourceRoomID
			}
			sameRoomExistingTask = tDetail.SourceRoomID != "" && tDetail.SourceRoomID == q.RoomID
			lookupIDs := []string{d.AuthorizationID, tDetail.SourceMessageID}
			if targetRoom != q.RoomID {
				if srcMessages, err := s.projectStudioRepo.ListMessagesByRoomID(ctx, targetRoom); err == nil {
					for i := range srcMessages {
						for _, lid := range lookupIDs {
							if lid != "" && (srcMessages[i].ID == lid || matchMessageID(srcMessages[i].ID, lid)) && srcMessages[i].AuthorType == "user" && !srcMessages[i].CreatedAt.After(q.CreatedAt) {
								authorization = &srcMessages[i]
								d.AuthorizationID = srcMessages[i].ID
								break
							}
						}
						if authorization != nil {
							break
						}
					}
				}
				if store, ok := s.projectStudioRepo.(db.InboxRequestRepository); ok {
					if requests, e := store.ListInboxRequests(ctx, targetRoom); e == nil {
						for _, request := range requests {
							for _, lid := range lookupIDs {
								if lid != "" && (request.MessageID == lid || matchMessageID(request.MessageID, lid)) && request.OwnerID == q.OwnerID && request.State != "canceled" && request.State != "cancelled" && request.State != "cancelling" {
									authenticatedApproval = true
									authorizationRequestID = request.RequestID
									break
								}
							}
							if authenticatedApproval {
								break
							}
						}
					}
				}
			} else {
				// Same room fallback for tDetail.SourceMessageID
				if authorization == nil {
					for i := range messages {
						if tDetail.SourceMessageID != "" && (messages[i].ID == tDetail.SourceMessageID || matchMessageID(messages[i].ID, tDetail.SourceMessageID)) && messages[i].AuthorType == "user" && !messages[i].CreatedAt.After(q.CreatedAt) {
							authorization = &messages[i]
							d.AuthorizationID = messages[i].ID
							break
						}
					}
				}
				if !authenticatedApproval {
					if store, ok := s.projectStudioRepo.(db.InboxRequestRepository); ok {
						if requests, e := store.ListInboxRequests(ctx, q.RoomID); e == nil {
							for _, request := range requests {
								if tDetail.SourceMessageID != "" && (request.MessageID == tDetail.SourceMessageID || matchMessageID(request.MessageID, tDetail.SourceMessageID)) && request.OwnerID == q.OwnerID && request.State != "canceled" && request.State != "cancelled" && request.State != "cancelling" {
									authenticatedApproval = true
									authorizationRequestID = request.RequestID
									if authorization == nil {
										for i := range messages {
											if (messages[i].ID == tDetail.SourceMessageID || matchMessageID(messages[i].ID, tDetail.SourceMessageID)) && !messages[i].CreatedAt.After(q.CreatedAt) {
												authorization = &messages[i]
												break
											}
										}
									}
									break
								}
							}
						}
					}
				}
			}
		}
	}
	// Fallback to the latest authentic user message in the room for either a
	// delegation that cited no authorization at all, or a same-room continuation
	// of an already-approved task where the coordinator cited a stale/system ID
	// (e.g. a task handoff or delivery message) while the Owner actually spoke.
	if (explicitAuthorizationID == "" || sameRoomExistingTask) && !d.Reconcile && (authorization == nil || !authenticatedApproval) {
		for i := len(messages) - 1; i >= 0; i-- {
			if messages[i].AuthorType == "user" && !messages[i].CreatedAt.After(q.CreatedAt) {
				if store, ok := s.projectStudioRepo.(db.InboxRequestRepository); ok {
					if requests, e := store.ListInboxRequests(ctx, q.RoomID); e == nil {
						for _, req := range requests {
							if (req.MessageID == messages[i].ID || matchMessageID(req.MessageID, messages[i].ID)) && req.OwnerID == q.OwnerID && req.State != "canceled" && req.State != "cancelled" && req.State != "cancelling" {
								authorization = &messages[i]
								d.AuthorizationID = messages[i].ID
								authenticatedApproval = true
								authorizationRequestID = req.RequestID
								break
							}
						}
					}
				}
				if authorization != nil && authenticatedApproval {
					break
				}
			}
		}
	}
	if authorization == nil || !authenticatedApproval {
		return fail("approval must come from a user message in this conversation")
	}
	if d.Reconcile && explicitAuthorizationID != authorization.ID {
		return fail("retry must preserve the original authorization message")
	}
	if decision := decodeInboxPlanDecision(authorization.Content); decision != nil && decision.Action == "defer" {
		return fail("deferring a plan does not authorize execution")
	}
	explicitPlanOrContinuation := decodeInboxPlanDecision(authorization.Content) != nil || d.ProposalID != ""
	approvedPlan, planErr := s.delegationPlan(ctx, authorization, q.OwnerID, q.AgentID)
	if planErr != nil {
		if explicitPlanOrContinuation {
			return fail("the saved proposal could not be verified (" + delegationFailureCause(planErr) + ")")
		}
		approvedPlan = nil
	}
	// A stale approval/continuation card from an earlier turn only governs
	// approvals referencing that card (button click, proposal reference, or
	// matching title). It must never block an owner's fresh unrelated bug
	// report or request in the same room.
	if approvedPlan != nil && !explicitPlanOrContinuation && currentUserTurn && authenticatedCurrentTurn &&
		(approvedPlan.Plan.Continuation != nil ||
			(d.Title != "" && !strings.EqualFold(strings.TrimSpace(d.Title), strings.TrimSpace(approvedPlan.Plan.Title))) ||
			(d.ProjectID != "" && approvedPlan.Plan.ProjectID != "" && !strings.EqualFold(strings.TrimSpace(d.ProjectID), strings.TrimSpace(approvedPlan.Plan.ProjectID)))) {
		approvedPlan = nil
	}
	if d.ProposalID != "" {
		if !authenticatedCurrentTurn || d.AuthorizationID != q.MessageID || approvedPlan == nil || approvedPlan.MessageID != d.ProposalID {
			return fail("the proposal reference does not match this owner's current saved plan")
		}
		if approvedPlan.Plan.Continuation == nil {
			*d = inboxDelegation{
				Title:              approvedPlan.Plan.Title,
				Description:        approvedPlan.Plan.Description,
				ProjectID:          approvedPlan.Plan.ProjectID,
				ProjectName:        approvedPlan.Plan.ProjectName,
				AuthorizationID:    q.MessageID,
				ExecutionCategory:  approvedPlan.Plan.ExecutionCategory,
				RequiredStages:     approvedPlan.Plan.RequiredStages,
				AllowPush:          approvedPlan.Plan.AllowPush,
				AllowDeploy:        approvedPlan.Plan.AllowDeploy,
				ReadOnlyRepository: approvedPlan.Plan.ReadOnlyRepository,
			}
		}
	}
	if plan := approvedPlan; plan != nil && plan.Plan.Continuation != nil {
		c := plan.Plan.Continuation
		if d.TaskID != "" && d.TaskID != c.TaskID {
			// The Owner is explicitly revising a different task, not approving
			// this older task's continuation card.
			approvedPlan = nil
		} else if d.TaskID == c.TaskID && currentUserTurn && authenticatedCurrentTurn && d.Action != "save" && d.ProposalID == "" {
			// An authenticated Owner turn explicitly revising the same task
			// supersedes the stale continuation card even if the SM omits dod_checklist.
			approvedPlan = nil
		} else if d.Action == "save" || d.TaskID != c.TaskID || d.ProjectID != plan.Plan.ProjectID || d.Revision != c.Revision {
			return fail("the continuation differs from the approved recommendation")
		}
	}
	// Authentication proves who sent a turn; it does not make a pure question
	// permission to start or retry work. Trust the coordinator's language-agnostic
	// intent classification on authenticated owner turns instead of rejecting
	// non-listed languages/phrasings with an Indonesian/English word list, while
	// keeping deterministic guards: owner auth, saved plan matching,
	// project binding, read-only capabilities, and negative boundaries below.
	if d.Action != "save" && currentUserTurn && authenticatedCurrentTurn {
		if strings.EqualFold(strings.TrimSpace(d.ExecutionCategory), "readonly") {
			// Enforce a hard server-side read-only capability contract so a
			// readonly lookup can never mutate, push, or deploy.
			deny := false
			allowReadOnly := true
			d.ExecutionCategory = "readonly"
			d.AllowPush = &deny
			d.AllowDeploy = &deny
			d.ReadOnlyRepository = &allowReadOnly
		}
	}
	if d.Reconcile {
		status, reconcileErr := s.prepareReconciliationDelegation(ctx, q, d)
		if reconcileErr != nil {
			return fail(reconcileErr.Error())
		}
		if status != "" {
			return deduplicateWorkLinks(status)
		}
	}
	if plan := approvedPlan; plan != nil && d.TaskID == "" {
		if d.Action == "save" || !s.matchesApprovedPlan(ctx, d, plan.Plan) {
			return fail("the delegation differs from the approved plan")
		}
		if d.ExecutionCategory == "" && plan.Plan.ExecutionCategory != "" {
			d.ExecutionCategory = plan.Plan.ExecutionCategory
		}
		if len(d.RequiredStages) == 0 && len(plan.Plan.RequiredStages) > 0 {
			d.RequiredStages = append([]string{}, plan.Plan.RequiredStages...)
		}
		if d.AllowPush == nil && plan.Plan.AllowPush != nil {
			v := *plan.Plan.AllowPush
			d.AllowPush = &v
		}
		if d.AllowDeploy == nil && plan.Plan.AllowDeploy != nil {
			v := *plan.Plan.AllowDeploy
			d.AllowDeploy = &v
		}
		if d.ReadOnlyRepository == nil && plan.Plan.ReadOnlyRepository != nil {
			v := *plan.Plan.ReadOnlyRepository
			d.ReadOnlyRepository = &v
		}
	}
	room, err := s.projectStudioRepo.GetRoomByID(ctx, q.RoomID)
	if err != nil || room == nil {
		return fail("conversation is unavailable")
	}
	var t *task.TaskDetailResponse
	d.TaskID = strings.TrimSpace(strings.Trim(d.TaskID, "`\"'"))
	if d.TaskID != "" && strings.TrimSpace(d.Title) != "" && strings.TrimSpace(d.Description) != "" {
		switch strings.ToLower(d.TaskID) {
		case "none", "null", "new", "n/a", "-", "undefined":
			d.TaskID = ""
		}
	}
	if d.TaskID != "" {
		t, err = s.taskSvc.GetTaskDetail(ctx, d.TaskID)
		if (err != nil || t == nil) && !strings.HasPrefix(d.TaskID, "msg_") && !strings.HasPrefix(d.TaskID, "task_") {
			if alt, altErr := s.taskSvc.GetTaskDetail(ctx, "msg_"+d.TaskID); altErr == nil && alt != nil {
				t, err = alt, nil
				d.TaskID = alt.ID
			}
		}
		if (err != nil || t == nil) && len(d.TaskID) >= 8 {
			if roomTasks, listErr := s.taskSvc.ListTasks(ctx, task.TaskFilter{SourceRoomID: q.RoomID}); listErr == nil {
				var matchedID string
				matches := 0
				for _, cand := range roomTasks {
					if strings.HasPrefix(cand.ID, d.TaskID) || strings.HasPrefix(strings.TrimPrefix(cand.ID, "msg_"), d.TaskID) {
						matchedID = cand.ID
						matches++
					}
				}
				if matches == 1 {
					if alt, altErr := s.taskSvc.GetTaskDetail(ctx, matchedID); altErr == nil && alt != nil {
						t, err = alt, nil
						d.TaskID = alt.ID
					}
				}
			}
		}
		if err != nil || t == nil {
			log.Printf("inbox delegation task_id lookup failed room=%s raw_task_id=%q err=%v", q.RoomID, d.TaskID, err)
			return fail("the task could not be found")
		}
		freshOwnerTurn := currentUserTurn && authenticatedCurrentTurn && q.MessageID != t.SourceMessageID
		if d.ProjectID == "" || (!freshOwnerTurn && d.ProjectID != t.ProjectID) {
			d.ProjectID = t.ProjectID
		}
	} else if roomAgentID(room.Topic) == "" && !s.isCustomerRoom(ctx, q.RoomID) && room.ProjectID != "" && !project.IsSystemProjectID(room.ProjectID) && !project.IsSystemProjectID(d.ProjectID) && room.ProjectID != d.ProjectID {
		return fail("the plan belongs to another project")
	}
	if d.ProjectID == "" {
		// Installation-level host maintenance always binds to the system ops
		// project; never materialize a blank user project named "ops".
		if project.IsOpsProjectName(d.ProjectName) {
			opsProject, opsErr := s.projectSvc.EnsureOps(ctx)
			if opsErr != nil || opsProject == nil {
				return fail("the system ops project could not be prepared (" + delegationFailureCause(opsErr) + ")")
			}
			d.ProjectID = opsProject.ID
		}
		// A generic Default label may use the active conversation project or
		// the sole active registered project, never an arbitrary list entry.
		if d.ProjectID == "" && strings.TrimSpace(d.ProjectName) == "" {
			if room.ProjectID != "" && !project.IsSystemProjectID(room.ProjectID) {
				if rp, rpErr := s.projectSvc.Get(ctx, room.ProjectID); rpErr == nil && isSelectableUserProject(rp) {
					d.ProjectID = rp.ID
				}
			}
			if d.ProjectID == "" && !s.isCustomerRoom(ctx, q.RoomID) && s.projectSvc != nil {
				if def, defErr := s.projectSvc.EnsureDefault(ctx); defErr == nil && def != nil {
					d.ProjectID = def.ID
				}
			}
		}
		if d.ProjectID == "" && strings.TrimSpace(d.ProjectName) == "" {
			return fail("choose a project before starting customer work")
		}
		if d.ProjectID == "" && strings.EqualFold(strings.TrimSpace(d.ProjectName), project.ProjectIDDefault) {
			if room.ProjectID != "" && !project.IsSystemProjectID(room.ProjectID) {
				if p, err := s.projectSvc.Get(ctx, room.ProjectID); err == nil && isSelectableUserProject(p) {
					d.ProjectID = p.ID
				}
			}
			if d.ProjectID == "" {
				projects, err := s.projectSvc.List(ctx)
				if err != nil {
					return fail("the registered projects could not be read; retry project selection before starting work")
				}
				for _, p := range projects {
					if isSelectableUserProject(p) {
						if d.ProjectID != "" {
							return fail("the project is ambiguous; select the matching registered project from the approved context before starting work")
						}
						d.ProjectID = p.ID
					}
				}
			}
			if d.ProjectID == "" {
				return fail("no active project matches Default; propose a named project before starting work")
			}
		}
		if d.ProjectID == "" && strings.TrimSpace(d.ProjectName) != "" {
			id := "proj_" + strings.ReplaceAll(delegationMessageID("project:"+q.RoomID+":"+d.AuthorizationID+":"+d.ProjectName), "-", "")
			project, e := s.projectSvc.CreateManagedWorkspace(ctx, id, d.ProjectName)
			if e != nil {
				return fail("the project could not be prepared (" + delegationFailureCause(e) + "); clarify its name or restore the archived project")
			}
			d.ProjectID = project.ID
		}
	}
	p, err := s.projectSvc.Get(ctx, d.ProjectID)
	if (err != nil || p == nil) && s.projectSvc != nil && project.IsOpsProjectName(d.ProjectID) {
		if opsProject, opsErr := s.projectSvc.EnsureOps(ctx); opsErr == nil && opsProject != nil {
			p = opsProject
			d.ProjectID = opsProject.ID
			err = nil
		}
	}
	if (err != nil || p == nil) && s.projectSvc != nil {
		if projects, lErr := s.projectSvc.List(ctx); lErr == nil {
			wantID := strings.TrimSpace(d.ProjectID)
			wantName := strings.TrimSpace(d.ProjectName)
			for _, candidate := range projects {
				if !isSelectableUserProject(candidate) {
					continue
				}
				if strings.EqualFold(candidate.Name, wantID) || strings.EqualFold(candidate.RepoName, wantID) || (wantName != "" && strings.EqualFold(candidate.Name, wantName)) {
					p = candidate
					d.ProjectID = candidate.ID
					err = nil
					break
				}
			}
		}
	}
	if err != nil || p == nil || (p.IsArchived && !project.IsSystemProjectID(p.ID)) {
		return fail("the selected project is unavailable or archived")
	}
	if d.ProjectName == "" && p.Name != "" {
		d.ProjectName = p.Name
	}
	if d.ProjectID != "" && (room.ProjectID == "default" || room.ProjectID == "" || s.isCustomerRoom(ctx, q.RoomID) || (roomAgentID(room.Topic) != "" && room.ProjectID != d.ProjectID)) {
		room.ProjectID = d.ProjectID
		if err := s.projectStudioRepo.UpdateRoom(ctx, room); err != nil {
			log.Printf("[delegation] room=%s update project=%s failed: %v", room.ID, d.ProjectID, err)
		}
	}
	targetAgent := q.AgentID
	if strings.TrimSpace(d.AgentID) != "" {
		cleanAgent := strings.TrimSpace(d.AgentID)
		if s.agentRepo != nil {
			cleanID := strings.TrimPrefix(cleanAgent, "@")
			if ag, e := s.agentRepo.GetAgentByID(ctx, cleanAgent); e == nil && ag != nil {
				targetAgent = ag.ID
			} else if ag, e := s.agentRepo.GetAgentByID(ctx, "agent_"+cleanID); e == nil && ag != nil {
				targetAgent = ag.ID
			} else if ags, e := s.agentRepo.ListAgents(ctx, db.AgentFilter{}); e == nil {
				for _, a := range ags {
					if strings.EqualFold(a.ID, cleanAgent) || strings.EqualFold(a.ID, "agent_"+cleanID) || strings.EqualFold(a.Name, cleanAgent) || strings.EqualFold(strings.TrimPrefix(a.Name, "@"), cleanID) {
						targetAgent = a.ID
						break
					}
				}
			}
		} else {
			targetAgent = cleanAgent
		}
	}
	if d.TaskID != "" {
		if targetAgent != "" && targetAgent != t.AssignedAgent {
			if _, err := s.taskSvc.UpdateTask(ctx, t.ID, "coordinator", task.UpdateTaskRequest{AssignedAgent: &targetAgent}); err != nil {
				log.Printf("[delegation] task=%s assign agent=%s failed: %v", t.ID, targetAgent, err)
			} else {
				t.AssignedAgent = targetAgent
			}
		}
		if !s.taskContinuationAfterCancel(ctx, q, t) {
			return fail("the work was cancelled; a new user instruction is required to continue")
		}
		if approvedPlan != nil && approvedPlan.Plan.Continuation != nil {
			continuation := approvedPlan.Plan.Continuation
			if saved, ok := reviewAssessment(t, continuation.AssessmentRequestID); ok && saved.RemainingWork == "verification" {
				if attemptIsReadOnlyObservation(t.LatestAttempt, t.Activities) || s.independentCodeReviewMissing(ctx, t) {
					return wrapResult(s.resumeApprovedVerification(ctx, q, t, continuation.AssessmentRequestID, saved))
				}
				d.Revision = verificationReviewRevision(d.Revision)
			}
		}
		if t.Status == task.TaskStatusDone && strings.TrimSpace(d.Revision) == "" {
			if s.isCustomerRoom(ctx, q.RoomID) {
				return wrapResult(acceptedCustomerTaskResult(t, t.Summary))
			}

			return wrapResult(fmt.Sprintf("Pekerjaan telah berhasil diselesaikan dan diverifikasi.\n\n[View work](%s)", taskWebPath(t.ProjectID, t.ID)))
		}
		freshOwnerContinuation := currentUserTurn && authenticatedCurrentTurn && q.MessageID != t.SourceMessageID
		// Autonomous revision cycles must stop at the correction budget. Do not
		// gate this on a resolved user authorization message: internal manager
		// and review turns are system-authored, so authorization is routinely
		// nil (or not the source message) for exactly the continuations this
		// budget exists to bound. A genuine owner turn is exempt above and
		// starts a fresh cycle; everything else parks for reassessment.
		if !freshOwnerContinuation && strings.TrimSpace(d.Revision) != "" && s.retryBudgetExhausted(ctx, q, t, d.Revision) {
			reviewStatus := task.TaskStatusBlocked
			if _, err := s.taskSvc.UpdateTask(ctx, t.ID, "coordinator", task.UpdateTaskRequest{Status: &reviewStatus}); err != nil {
				log.Printf("[delegation] task=%s set blocked after budget stop failed: %v", t.ID, err)
			} else {
				t.Status = task.TaskStatusBlocked
			}
			if s.queueManagerFromConversation(ctx, q, t) {
				return wrapResult("Cuan menilai langkah berikutnya dari hasil terakhir.\n\n[View work](" + taskWebPath(t.ProjectID, t.ID) + ")")
			}
			return wrapResult("Hasil pekerjaan belum bisa dipastikan.\n\n[View work](" + taskWebPath(t.ProjectID, t.ID) + ")")
		}
		if t.Status == task.TaskStatusDone {
			review := task.TaskStatusReview
			if _, err = s.taskSvc.UpdateTask(ctx, t.ID, "coordinator", task.UpdateTaskRequest{Status: &review}); err != nil {
				return fail("the task could not be returned for correction")
			}
		}
		projectChanged := freshOwnerContinuation && p != nil && p.ID != "" && p.ID != t.ProjectID && (t.Status == task.TaskStatusBacklog || t.Status == task.TaskStatusBlocked)
		if freshOwnerContinuation && p != nil && p.ID != "" && p.ID != t.ProjectID && !projectChanged {
			d.ProjectID = t.ProjectID
			log.Printf("[delegation] task=%s keep project=%s (requested=%s, status=%s not backlog/blocked)", t.ID, t.ProjectID, p.ID, t.Status)
		}
		trimmedTitle := strings.TrimSpace(d.Title)
		titleChanged := freshOwnerContinuation && trimmedTitle != "" && !strings.EqualFold(trimmedTitle, strings.TrimSpace(t.Title)) && (projectChanged || strings.Contains(t.Instructions, "\nApproved phase:"))
		hasLegacyPlan := strings.Contains(t.Instructions, "\nApproved phase:") || strings.Contains(t.Instructions, "\nOriginal approved plan:")
		supersedesLegacyPlan := freshOwnerContinuation && strings.TrimSpace(d.Revision) != "" && (projectChanged || hasLegacyPlan)
		refreshCustomerHistory := freshOwnerContinuation && s.isCustomerRoom(ctx, q.RoomID)
		if currentUserTurn && authenticatedCurrentTurn && (d.AllowPush != nil || d.AllowDeploy != nil || d.ReadOnlyRepository != nil || d.RequiredStages != nil || len(d.DoDChecklist) > 0 || projectChanged || titleChanged || supersedesLegacyPlan || refreshCustomerHistory) {
			if invalid := task.InvalidStages(d.RequiredStages); len(invalid) > 0 {
				return fail("the requested stages are invalid")
			}
			var pubReq task.UpdateTaskRequest
			if projectChanged {
				projectIDs := []string{p.ID}
				pubReq.ProjectIDs = &projectIDs
			}
			if titleChanged {
				nextTitle := truncateRunes(trimmedTitle, 200)
				pubReq.Title = &nextTitle
			}
			updatedInstructions := t.Instructions
			instructionsChanged := false
			if d.AllowPush != nil || d.AllowDeploy != nil || d.ReadOnlyRepository != nil {
				curPolicy := executionpolicy.FromInstructions(updatedInstructions)
				allowPush := !curPolicy.DenyPush
				if d.AllowPush != nil {
					allowPush = *d.AllowPush
				}
				allowDeploy := !curPolicy.DenyDeploy
				if d.AllowDeploy != nil {
					allowDeploy = *d.AllowDeploy
				}
				readOnly := curPolicy.ReadOnlyRepository
				if d.ReadOnlyRepository != nil {
					readOnly = *d.ReadOnlyRepository
				}
				updatedInstructions = executionpolicy.UpsertContract(updatedInstructions, allowPush, allowDeploy, readOnly)
				instructionsChanged = true
			}
			if supersedesLegacyPlan {
				updatedInstructions = appendOwnerScopeOverride(updatedInstructions, d.Revision)
				instructionsChanged = true
			}
			if refreshCustomerHistory {
				if next := appendOwnerAuthorizedCustomerHistory(updatedInstructions, messages, d.AuthorizationID); next != updatedInstructions {
					updatedInstructions = next
					instructionsChanged = true
				}
			}
			if credSummary := s.formatContactCredentialSummary(ctx, q.RoomID); credSummary != "" && !strings.Contains(updatedInstructions, credSummary) {
				updatedInstructions += "\n\n" + credSummary
				instructionsChanged = true
			}
			if instructionsChanged {
				pubReq.Instructions = &updatedInstructions
			}
			if d.RequiredStages != nil {
				normalized := task.NormalizeStages(d.RequiredStages)
				pubReq.RequiredStages = &normalized
			}
			if len(d.DoDChecklist) > 0 {
				if projectChanged {
					rawDoD := make([]string, 0, len(d.DoDChecklist))
					for _, item := range d.DoDChecklist {
						if !item.NotApplicable && strings.TrimSpace(item.Text) != "" {
							rawDoD = append(rawDoD, item.Text)
						}
					}
					if len(rawDoD) > 0 {
						replaced := normalizeStructuredDoD(rawDoD)
						pubReq.DoDChecklist = &replaced
					}
				} else {
					merged := mergeRevisedDoDChecklist(t.DoDChecklist, d.DoDChecklist)
					pubReq.DoDChecklist = &merged
				}
			}
			if _, upErr := s.taskSvc.UpdateTask(ctx, t.ID, "coordinator", pubReq); upErr != nil {
				if projectChanged {
					return fail("the task project could not be updated: " + delegationFailureCause(upErr))
				}
				return fail("the task publication policy could not be updated")
			}
			if refreshed, getErr := s.taskSvc.GetTaskDetail(ctx, t.ID); getErr == nil && refreshed != nil {
				t = refreshed
				if pubReq.Instructions != nil || pubReq.ProjectIDs != nil {
					_ = s.taskSvc.SupersedeStaleQueuedLaunches(ctx, t.ID, task.LaunchInstructionsHash(t.Instructions))
				}
			}
		}
		// Revision feedback belongs to the launch/checkpoint, not approved criteria.

	} else {
		// At most one task per user-approved scope. Repeated responses reuse it.
		approvalText, _ := decodeAttachmentMessage(authorization.Content)
		history := messages
		ownerAuthorizedCustomerCreds := false
		if s.isCustomerRoom(ctx, q.RoomID) {
			if currentUserTurn && authenticatedCurrentTurn {
				ownerAuthorizedCustomerCreds = true
			} else {
				history = redactCustomerCredentialContext(messages)
			}
		}
		historyContext := formatConversationHistoryContext(history, d.AuthorizationID, 10)
		contractLine := ""
		if d.AllowPush != nil || d.AllowDeploy != nil || d.ReadOnlyRepository != nil {
			allowPush := d.AllowPush == nil || *d.AllowPush
			allowDeploy := d.AllowDeploy == nil || *d.AllowDeploy
			readOnly := d.ReadOnlyRepository != nil && *d.ReadOnlyRepository
			contractLine = "\n" + executionpolicy.FormatContract(allowPush, allowDeploy, readOnly)
		}
		instructions := "Cuan managed delegation v1.\n" + delegationScopeDigest(*d) + contractLine + "\n" + d.Description + "\n\nApproval message: " + d.AuthorizationID + "\nUser authorization: " + approvalText + attachmentContextWithBudget(q.OwnerID, s.inboxAttachmentIDs(ctx, q), 0) + "\nConversation: " + q.RoomID
		if batchBoundary := formatBatchScopeBoundary(*d); batchBoundary != "" {
			instructions += batchBoundary
		}
		if d.ProjectID == project.ProjectIDOps {
			instructions += "\n\nHost scope: This task targets the local Cuan host installation itself (project 'ops' / Server Ops; no external repository or separate server). inspect_system_health and runner disk checks read this same host directly."
		}
		if plan := decodeApprovedInboxPlan(authorization.Content); plan != nil && len(plan.Plan.ResolveRoomIDs) > 0 {
			instructions += "\n\nApproved Inbox resolution room IDs: " + strings.Join(plan.Plan.ResolveRoomIDs, ", ")
			instructions += "\nUse cuan chat resolve ROOM_ID or resolve_inbox_conversation for these rooms."
		}
		if historyContext != "" {
			instructions += "\n\n" + historyContext
		}
		if ownerAuthorizedCustomerCreds {
			instructions += "\n\n" + customerCredentialHygieneNote
		}
		if credSummary := s.formatContactCredentialSummary(ctx, q.RoomID); credSummary != "" {
			instructions += "\n\n" + credSummary
		}
		if d.batchTotal > 1 {
			instructions += "\n\nReport actual progress and verification evidence. Stay strictly within this single task's scope (do NOT absorb sibling batch items). Negative boundaries and explicit requests from the conversation history above apply to this item; do not introduce unsolicited redesigns or expand scope beyond what was asked."
		} else {
			instructions += "\n\nReport actual progress and verification evidence. Stay within this scope. Negative boundaries and explicit requests from the conversation history above are the single source of truth; do not introduce unsolicited redesigns or expand scope beyond what was asked."
		}
		if d.Reconcile {
			instructions += "\n\n" + inboxReconciliationExecutionContract
		}
		rawDoD := make([]string, 0, len(d.DoDChecklist))
		for _, item := range d.DoDChecklist {
			rawDoD = append(rawDoD, item.Text)
		}
		dodChecklist := normalizeStructuredDoD(rawDoD)
		if approvedPlan != nil && len(approvedPlan.Plan.DoDChecklist) > 0 {
			// Locked to the Owner-approved plan so delegation cannot alter or
			// inject criteria after approval.
			dodChecklist = normalizeStructuredDoD(approvedPlan.Plan.DoDChecklist)
		}
		taskTitle := truncateRunes(strings.TrimSpace(d.Title), 200)
		if plan := approvedPlan; plan != nil {
			if phase, outcome, ok := approvedPhaseStart(plan.Plan); ok {
				taskTitle = phaseTaskTitle(phase, outcome)
				dodChecklist = []task.DoDItem{{Text: truncateRunes(strings.TrimSpace(outcome), 4000)}}
				instructions += fmt.Sprintf("\n\nActive Phase: %d\nApproved active outcome: %s\nExecute and verify ONLY this active phase. The complete approved plan above preserves context and limits; later phases are not this task's deliverables. The coordinator starts the next phase after this result is accepted.", phase, outcome)
			}
		}
		maxInstructionsRunes := 180000
		if p != nil {
			if snapshotLen := len([]rune(project.SnapshotProjectGuidance("", p))); snapshotLen > 0 {
				if budget := 200000 - snapshotLen - 64; budget < maxInstructionsRunes {
					maxInstructionsRunes = budget
				}
				if maxInstructionsRunes < 1000 {
					maxInstructionsRunes = 1000
				}
			}
		}
		if len([]rune(instructions)) > maxInstructionsRunes {
			instructions = truncateRunes(instructions, maxInstructionsRunes)
		}
		// Lane inference must see the same final text the worker receives, not
		// only the reconcile description; otherwise explicit artifact/read-only
		// scopes were classified as code and forced through publication gates.
		// Credential redaction happens once at the task creation boundary.
		if d.ExecutionCategory == "" {
			d.ExecutionCategory = task.InferExecutionCategoryWithStages(taskTitle, instructions, d.RequiredStages)
		}
		taskSourceID := d.AuthorizationID
		if d.batchSourceID != "" {
			taskSourceID = d.batchSourceID
		}
		created, e := s.taskSvc.CreateTaskFromMessage(ctx, q.OwnerID, taskSourceID, task.CreateTaskRequest{
			SourceMessageID:   d.AuthorizationID,
			SourceRoomID:      q.RoomID,
			ProjectID:         d.ProjectID,
			Title:             taskTitle,
			Instructions:      instructions,
			AssignedAgent:     targetAgent,
			ExecutionCategory: d.ExecutionCategory,
			DoDChecklist:      dodChecklist,
			RequiredStages:    d.RequiredStages,
		})
		if e != nil {
			log.Printf("inbox delegation failed to create task room=%s auth=%s: %v", q.RoomID, d.AuthorizationID, e)
			recordInboxReviewLaunchError(ctx, e)
			return fail("the task could not be saved: " + delegationFailureCause(e))
		}
		_, _ = s.syncRoomTitleOnTaskCreated(ctx, q.RoomID, taskTitle, q.OwnerID)
		t, err = s.taskSvc.GetTaskDetail(ctx, created.ID)
		if err != nil {
			recordInboxReviewLaunchError(ctx, err)
			return fail("the saved task could not be loaded: " + delegationFailureCause(err))
		}
	}
	if d.TaskID == "" {
		if !strings.Contains(t.Instructions, "\n"+delegationScopeDigest(*d)+"\n") {
			return fail("this approval is already bound to another scope; approve the changed plan separately")
		}
		if t.SourceRoomID != q.RoomID || t.ProjectID != d.ProjectID {
			return fail("the saved task belongs to another scope")
		}
	}
	if d.Action == "save" {
		return wrapResult("The work is saved and has not been started.\n\n[View work](" + taskWebPath(t.ProjectID, t.ID) + ")")
	}
	s.publishInbox(q.RoomID)
	launchID := q.RequestID
	if d.Reconcile {
		d.Revision = inboxReconciliationExecutionContract + "\n\n" + d.Revision
	}
	sourceRequestID := authorizationRequestID
	if d.TaskID != "" {
		if store, ok := s.projectStudioRepo.(db.InboxRequestRepository); ok {
			roomsToCheck := []string{q.RoomID}
			if t != nil && t.SourceRoomID != "" && t.SourceRoomID != q.RoomID {
				roomsToCheck = append(roomsToCheck, t.SourceRoomID)
			}
			for _, rid := range roomsToCheck {
				if requests, e := store.ListInboxRequests(ctx, rid); e == nil {
					for _, request := range requests {
						if s.originMatchesTask(ctx, t, request) && request.OwnerID == q.OwnerID && request.State != "canceled" && request.State != "cancelled" && request.State != "cancelling" {
							sourceRequestID = request.RequestID
						}
					}
				}
			}
		}
		if phase, err := s.phaseApproval(ctx, t, q.OwnerID, q.RoomID); err == nil && d.AuthorizationID == phase.Root.SourceMessageID {
			// Generated phase requests are not independent approval receipts.
			// The durable launch must retain the original root request as well.
			sourceRequestID = phase.Request.RequestID
		}
		if t != nil && len(t.Attempts) > 0 {
			if launch, err := s.taskSvc.LatestLaunch(ctx, t.ID); err == nil && launch != nil && launch.RequestID == launchID {
				launchID = delegationMessageID(fmt.Sprintf("task-continuation:%s:%s:%d", d.TaskID, q.RequestID, len(t.Attempts)+1))
			}
		}
	} else {
		launchID = delegationMessageID("task-run:" + q.RoomID + ":" + d.AuthorizationID + d.batchKey)
	}
	if s.verifiedImplementationCorrectionAllowed(ctx, q, t, d.Revision) {
		d.Revision += s.verifiedCorrectionExecutionContext(ctx, t)
	}
	launchResult := s.startAuthorizedLaunch(ctx, q, t, launchID, sourceRequestID, d.Revision)
	if strings.Contains(launchResult, "No new execution was started.") || strings.Contains(launchResult, "No execution was started.") {
		return deduplicateWorkLinks(launchResult)
	}
	return wrapResult(launchResult)

}

// isTrailingQuestion reports whether text ends with a universal question mark
// (ASCII, fullwidth, or Arabic) without relying on a language-specific word list.
func isTrailingQuestion(text string) bool {
	trimmed := strings.TrimSpace(text)
	return strings.HasSuffix(trimmed, "?") ||
		strings.HasSuffix(trimmed, "？") ||
		strings.HasSuffix(trimmed, "؟")
}

// inboxContentCarriesAction reports whether the reply already carries a
// non-delegation application action. A topic-title fence is metadata, not an
// action, so it must not exempt a claim from the invariant.
func inboxContentCarriesAction(content string) bool {
	for _, marker := range inboxActionMarkerByKind {
		if strings.Contains(content, "```"+marker) {
			return true
		}
	}
	return false
}

func delegationMessageID(key string) string {
	h := fmt.Sprintf("%x", sha256.Sum256([]byte(key)))
	return h[:8] + "-" + h[8:12] + "-4" + h[13:16] + "-a" + h[17:20] + "-" + h[20:32]
}

// Bind replayed initial delegation to its first stored scope and action. This
// does not infer consent from natural language; structured approval is separate.
func delegationScopeDigest(d inboxDelegation) string {
	action := d.Action
	if action == "" {
		action = "run"
	}
	raw, _ := json.Marshal([]string{action, d.Title, d.Description, d.ProjectID})
	return fmt.Sprintf("Approved scope digest: %x", sha256.Sum256(raw))
}

func isDoDSectionHeader(text string) bool {
	return strings.HasSuffix(strings.TrimSpace(text), ":")
}

func normalizeDelegationText(s string) string {
	return strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n"))
}

func (s *Server) matchesApprovedPlan(ctx context.Context, d *inboxDelegation, expected inboxApprovalPlan) bool {
	if d == nil {
		return false
	}
	if normalizeDelegationText(d.Description) != normalizeDelegationText(expected.Description) {
		return false
	}
	normTitle := normalizeDelegationText(d.Title)
	titleMatches := normTitle == normalizeDelegationText(expected.Title)
	if !titleMatches {
		if phase, outcome, ok := approvedPhaseStart(expected); ok && normTitle == normalizeDelegationText(phaseTaskTitle(phase, outcome)) {
			titleMatches = true
		}
	}
	if !titleMatches {
		return false
	}
	if !s.matchesApprovedPlanProject(ctx, d, expected) {
		return false
	}
	d.Title = expected.Title
	d.Description = expected.Description
	d.ProjectID = expected.ProjectID
	d.ProjectName = expected.ProjectName
	return true
}

func (s *Server) matchesApprovedPlanProject(ctx context.Context, d *inboxDelegation, expected inboxApprovalPlan) bool {
	gotID := strings.TrimSpace(d.ProjectID)
	gotName := strings.TrimSpace(d.ProjectName)
	expID := strings.TrimSpace(expected.ProjectID)
	expName := strings.TrimSpace(expected.ProjectName)
	if expID != "" {
		if gotID == expID {
			if gotName == "" || expName == "" || strings.EqualFold(gotName, expName) {
				return true
			}
			if s.projectSvc != nil {
				if p, err := s.projectSvc.Get(ctx, expID); err == nil && p != nil && (strings.EqualFold(gotName, p.Name) || strings.EqualFold(gotName, p.RepoName)) {
					return true
				}
			}
			return false
		}
		if gotID == "" && gotName != "" && s.projectSvc != nil {
			if p, err := s.projectSvc.Get(ctx, expID); err == nil && p != nil && (strings.EqualFold(gotName, p.Name) || strings.EqualFold(gotName, p.RepoName)) {
				return true
			}
		}
		return false
	}
	if gotID == "" {
		return strings.EqualFold(gotName, expName)
	}
	if expName != "" && s.projectSvc != nil {
		if p, err := s.projectSvc.Get(ctx, gotID); err == nil && p != nil && (strings.EqualFold(expName, p.Name) || strings.EqualFold(expName, p.RepoName)) {
			return true
		}
	}
	return false
}

func normalizeStructuredDoD(raw []string) []task.DoDItem {
	if len(raw) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(raw))
	items := make([]task.DoDItem, 0, min(len(raw), 25))
	for _, entry := range raw {
		text := truncateRunes(strings.Join(strings.Fields(strings.TrimSpace(entry)), " "), 4000)
		if text == "" || isDoDSectionHeader(text) {
			continue
		}
		if _, dup := seen[text]; dup {
			continue
		}
		seen[text] = struct{}{}
		items = append(items, task.DoDItem{Text: text, Completed: false})
		if len(items) == 25 {
			break
		}
	}
	return items
}

func truncateRunes(s string, maxRunes int) string {
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	if maxRunes <= 3 {
		return string(runes[:maxRunes])
	}
	return string(runes[:maxRunes-3]) + "..."
}

func formatConversationHistoryContext(messages []db.ProjectMessage, authMsgID string, maxTurns int) string {
	if len(messages) == 0 {
		return ""
	}
	endIdx := len(messages) - 1
	for i, m := range messages {
		if m.ID == authMsgID {
			endIdx = i
			break
		}
	}
	startIdx := 0
	if endIdx-maxTurns+1 > 0 {
		startIdx = endIdx - maxTurns + 1
	}

	const maxTotalBudget = 60000
	const maxUserRunes = 8000
	const maxAgentRunes = 3000

	type turnItem struct {
		line string
	}
	var collected []turnItem
	usedRunes := 0
	// Identical long system/coordinator lines are the same information repeated
	// (review-ladder inputs embed the full scope per step). Keeping every copy
	// burns the 6000-rune budget on duplicates and crowds out unique turns, so
	// only the newest copy of an exact long line is kept. Short repeats are
	// genuine conversational turns and are never deduped.
	seenLongLines := make(map[string]bool)

	for i := endIdx; i >= startIdx; i-- {
		m := messages[i]
		author := "User"
		maxAllowed := maxUserRunes
		if m.AuthorType == "agent" {
			author = "Coordinator"
			maxAllowed = maxAgentRunes
		} else if m.AuthorType == "system" {
			author = "System"
			maxAllowed = maxAgentRunes
		} else if m.AuthorType == "user" && (strings.HasPrefix(m.AuthorName, "Visitor") || (m.AuthorID != "" && m.AuthorID != "operator_user" && m.AuthorName != "Owner" && m.AuthorName != "You")) {
			author = "Visitor"
			maxAllowed = maxUserRunes
		}
		text, ids := decodeAttachmentMessage(m.Content)
		text = strings.TrimSpace(text)
		if idx := strings.Index(text, "```cuan-delegate"); idx >= 0 {
			text = strings.TrimSpace(text[:idx])
		}
		if len(ids) > 0 {
			text += fmt.Sprintf(" [Attachments: %s]", strings.Join(ids, ", "))
		}
		if text == "" {
			continue
		}
		truncated := truncateRunes(text, maxAllowed)
		if (m.AuthorType == "system" || m.AuthorType == "agent") && len([]rune(truncated)) >= 200 {
			key := author + "\x00" + truncated
			if seenLongLines[key] {
				continue
			}
			seenLongLines[key] = true
		}
		line := fmt.Sprintf("- **%s**: %s\n", author, truncated)
		lineRunes := len([]rune(line))

		if len(collected) > 0 && usedRunes+lineRunes > maxTotalBudget {
			break
		}
		collected = append(collected, turnItem{line: line})
		usedRunes += lineRunes
	}

	if len(collected) == 0 {
		return ""
	}

	var sb strings.Builder
	sb.WriteString("## Authoritative Conversation History (Single Source of Truth)\n")
	for i := len(collected) - 1; i >= 0; i-- {
		sb.WriteString(collected[i].line)
	}
	return sb.String()
}
