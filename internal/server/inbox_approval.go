package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

const inboxApprovalInstruction = "When a concrete plan is ready, or when the user inquires about solving a project issue/defect ('harusnya gmn', 'solusinya gmn') and you need the user's approval before starting work, present its outcome, scope, limits and acceptance criteria in plain language, then end the reply with exactly one cuan-approval fenced JSON block, for example:\n```cuan-approval\n{\"title\":\"Set up and move app to new server\",\"description\":\"Phase 1: Check target server and project config. | Phase 2: Move app, data, and verify health without cutting over live DNS.\",\"project_id\":\"registered project ID\",\"execution_category\":\"ops\",\"required_stages\":[\"implement\",\"verify\"]}\n```\nFor an executable plan include description (the exact scope, limits and background context, up to 6000 characters), and a separate structured dod_checklist array of short, verifiable worker deliverables (never include background context, screenshot observations, or pipeline-owned push/deploy steps in dod_checklist), and either project_id or project_name in the same JSON. Also include execution_category: \"code\" when modifying files, source code, or schema; \"ops\" for server/database operations, publishing, or commands; or \"readonly\" when only reading, researching, or inspecting. Never downgrade an execution request (such as moving/migrating apps, fixing bugs, or setting up servers) into a standalone \"readonly\" audit with read_only_repository=true — even on the first turn of a new chat. Propose a concrete \"code\" or \"ops\" execution plan (allow_push/allow_deploy omitted or true unless the user explicitly withheld them) so any needed checks run as Phase 1 and execution continues automatically into the real work without another approval. For a multi-project goal (such as migrating multiple apps), you may optionally list target project IDs in \"allowed_project_ids\" as a progress checklist (not a permission restriction — you already have access to all registered projects) so execution tracks remaining projects smoothly until a real Owner gate (missing Owner-only credential or live traffic switch). Check each relevant project's saved env keys first (`get_project_environment`); when server/VPS credentials already live in a specific project (for example `VPS_IP`/`VPS_PASS`/`VPS_USER` in one app), bind the task or phase that needs those credentials to that project instead of binding everything to a different project that lacks them. For publication or non-development actions, also include \"approve_label\" (e.g. \"Setuju & Posting\") and \"action_note\" (a concise 1-sentence note explaining what clicking approve will execute). Also include required_stages, the acceptance stages this exact plan must reach: \"implement\" when the work must change something, \"verify\" when the result needs independent evidence, and \"publish\" only for code changes intended to ship on a project with auto-deploy/publication configured (never require \"publish\" on a project whose deployment target is not yet configured). Use an empty array when the plan only reads, researches or produces a standalone artifact. Omit required_stages entirely only when you genuinely cannot tell, which keeps the previous behaviour. If approved work must use files already shared in this conversation, include their exact IDs in optional \"attachment_ids\". The context may show a bounded index of files shared earlier; use it to copy the exact IDs needed, and include IDs for every required earlier file in \"attachment_ids\". Never guess IDs or copy files from another conversation. Files attached directly to this proposal are included in the approval handoff; attach only files needed for the approved task. Never claim an earlier file will be available to the task unless its ID is in \"attachment_ids\". The server checks that each file is still available to this Owner in this conversation and carries only those selected files into the approved task. Only set allow_push=false or allow_deploy=false when the user explicitly asks to withhold push or deployment; never set them to false merely because the user did not mention push or deploy. Do not include authorization_message_id, action, task_id or revision: user approval is recorded separately after this proposal. The application displays that description and a button to approve that exact plan. Never include git push or live production deploy steps in the developer execution description or checklist for managed-release code tasks because the native release pipeline handles branch push and deployment after review. Never hide extra scope in the description. To delegate Inbox resolution, describe which conversations will be resolved and set resolve_room_ids to their full UUIDs. Only an Owner-approved plan can grant that operation. The title is at most 200 characters. This marker creates a proposal and approval notification; it does not authorize or run anything until the user approves. Do not use it for greetings, casual chit-chat, already approved work or a completed result. Do not combine it with cuan-delegate or cuan-task blocks."

func decodeInboxApprovalMessage(author, content string) (string, *inboxApprovalPlan) {
	if author != "agent" {
		return content, nil
	}
	const marker = "```cuan-approval\n"
	unwrapped, _ := decodeAttachmentMessage(content)
	text := strings.TrimSpace(strings.ReplaceAll(unwrapped, "\r\n", "\n"))
	index := strings.LastIndex(text, marker)
	if index < 0 || strings.Count(text, marker) != 1 || strings.Contains(text, "```cuan-delegate") || strings.Contains(text, "```cuan-task") {
		return content, nil
	}
	tail := text[index+len(marker):]
	endFence := strings.Index(tail, "```")
	if endFence < 0 {
		return content, nil
	}
	raw := []byte(strings.TrimSpace(tail[:endFence]))
	if len(raw) > 32000 {
		return content, nil
	}
	// Some native providers echo delegation bookkeeping into a proposal. Accept
	// this one known non-executable field, but discard it: it can never authorize
	// work, select an owner, or enter the immutable approval snapshot.
	var value struct {
		inboxApprovalPlan
		AuthorizationMessageID string `json:"authorization_message_id,omitempty"`
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&value) != nil || json.Valid(raw) == false {
		return content, nil
	}
	if len(value.AuthorizationMessageID) > 200 {
		return content, nil
	}
	value.Title = strings.TrimSpace(value.Title)
	if value.Title == "" || len([]rune(value.Title)) > 200 {
		return content, nil
	}
	prose := strings.TrimSpace(text[:index] + "\n" + strings.TrimSpace(tail[endFence+3:]))
	return prose, &value.inboxApprovalPlan
}

func splitInboxApproval(author, content string) (string, string) {
	prose, plan := decodeInboxApprovalMessage(author, content)
	if plan == nil {
		return prose, ""
	}
	return prose, plan.Title
}

// The exact structured description is rendered beside the approval action.
// Client messages can select a persisted proposal, never supply its contents.
type inboxApprovalPlan struct {
	Title                    string   `json:"title"`
	Description              string   `json:"description,omitempty"`
	ProjectID                string   `json:"project_id,omitempty"`
	ProjectName              string   `json:"project_name,omitempty"`
	ExecutionCategory        string   `json:"execution_category,omitempty"`
	ApproveLabel             string   `json:"approve_label,omitempty"`
	ActionNote               string   `json:"action_note,omitempty"`
	ResolveRoomIDs           []string `json:"resolve_room_ids,omitempty"`
	ResolutionTaskID         string   `json:"resolution_task_id,omitempty"`
	ResolutionReviewCriteria []string `json:"resolution_review_criteria,omitempty"`
	// DoDChecklist carries structured verifiable acceptance criteria so
	// background prose or bulleted context in Description never leaks into
	// mandatory task completion gates.
	DoDChecklist []string `json:"dod_checklist,omitempty"`
	// RequiredStages declares which acceptance stages this work must reach.
	// Absent means "not declared" and keeps the previous behaviour.
	RequiredStages     []string               `json:"required_stages,omitempty"`
	AllowPush             *bool                  `json:"allow_push,omitempty"`
	AllowDeploy           *bool                  `json:"allow_deploy,omitempty"`
	ReadOnlyRepository    *bool                  `json:"read_only_repository,omitempty"`
	AutoContinueUntilGate *bool                  `json:"auto_continue_until_gate,omitempty"`
	MaxAutoSteps          int                    `json:"max_auto_steps,omitempty"`
	AllowedProjectIDs     []string               `json:"allowed_project_ids,omitempty"`
	AttachmentIDs         []string               `json:"attachment_ids,omitempty"`
	Continuation          *inboxContinuationPlan `json:"continuation,omitempty"`
}
type approvedInboxPlan struct {
	Action          string            `json:"action,omitempty"`
	MessageID       string            `json:"message_id"`
	Plan            inboxApprovalPlan `json:"plan"`
	AlreadyApproved bool              `json:"-"`
}

// A resolution-only approval runs in Inbox. Project-bound plans still delegate.
func (p inboxApprovalPlan) coordinatorResolution() bool {
	return len(p.ResolveRoomIDs) > 0 && p.ProjectID == "" && strings.TrimSpace(p.ProjectName) == ""
}

// autoContinueEnabled defaults to true for non-resolution, non-continuation
// plans so approved goals progress without baby steps unless explicitly set false.
func (p inboxApprovalPlan) autoContinueEnabled() bool {
	if p.coordinatorResolution() || p.Continuation != nil {
		return false
	}
	if p.AutoContinueUntilGate == nil {
		return true
	}
	return *p.AutoContinueUntilGate
}

func parseInboxApprovalPlan(content string) *inboxApprovalPlan {
	_, decoded := decodeInboxApprovalMessage("agent", content)
	if decoded == nil {
		return nil
	}
	p := *decoded
	p.ProjectID = strings.TrimSpace(p.ProjectID)
	p.ProjectName = strings.TrimSpace(p.ProjectName)
	if strings.TrimSpace(p.Description) == "" || len([]rune(p.Description)) > 6000 || len([]rune(p.ProjectName)) > 100 {
		return nil
	}
	if p.coordinatorResolution() {
		if p.Continuation != nil || (p.ExecutionCategory != "" && p.ExecutionCategory != task.ExecutionCategoryOps) ||
			len(p.RequiredStages) > 0 || p.AllowPush != nil || p.AllowDeploy != nil || p.ReadOnlyRepository != nil ||
			(p.AutoContinueUntilGate != nil && *p.AutoContinueUntilGate) || len(p.AllowedProjectIDs) > 0 {
			return nil
		}
		p.ExecutionCategory = task.ExecutionCategoryOps
	}
	if p.MaxAutoSteps < 0 || p.MaxAutoSteps > maxAllowedAutoContinueSteps {
		return nil
	}
	if len(p.AllowedProjectIDs) > 0 {
		seen := make(map[string]bool, len(p.AllowedProjectIDs))
		cleaned := make([]string, 0, len(p.AllowedProjectIDs))
		for _, id := range p.AllowedProjectIDs {
			trimmed := strings.TrimSpace(id)
			if trimmed == "" || seen[trimmed] {
				continue
			}
			seen[trimmed] = true
			cleaned = append(cleaned, trimmed)
		}
		p.AllowedProjectIDs = cleaned
	}
	if p.autoContinueEnabled() && p.MaxAutoSteps == 0 {
		p.MaxAutoSteps = defaultMaxAutoContinueSteps
	}
	if !p.coordinatorResolution() {
		if p.ProjectID == "" && p.ProjectName == "" {
			return nil
		} else if p.ProjectID == "" && project.IsOpsProjectName(p.ProjectName) {
			p.ProjectID = project.ProjectIDOps
			p.ProjectName = ""
		} else if p.ProjectID != "" && project.IsOpsProjectName(p.ProjectID) {
			p.ProjectID = project.ProjectIDOps
		} else if p.ProjectID != "" && strings.EqualFold(p.ProjectID, project.ProjectIDDefault) {
			p.ProjectID = project.ProjectIDDefault
		} else if p.ProjectID == "" && strings.EqualFold(p.ProjectName, project.ProjectIDDefault) {
			p.ProjectName = project.ProjectIDDefault
		}
	}
	if p.ResolutionTaskID != "" && (!p.coordinatorResolution() || !strings.HasPrefix(p.ResolutionTaskID, "msg_") ||
		!db.IsValidUUID(strings.TrimPrefix(p.ResolutionTaskID, "msg_"))) {
		return nil
	}
	if len(p.ResolutionReviewCriteria) > 0 {
		if p.ResolutionTaskID == "" || !p.coordinatorResolution() || len(p.ResolutionReviewCriteria) > 40 {
			return nil
		}
		seen := make(map[string]bool, len(p.ResolutionReviewCriteria))
		for _, criterion := range p.ResolutionReviewCriteria {
			if criterion == "" || criterion != strings.TrimSpace(criterion) || seen[criterion] {
				return nil
			}
			seen[criterion] = true
		}
		p.Description += "\n\nKriteria yang disetujui untuk diverifikasi dengan bukti arsip server:\n- " +
			strings.Join(p.ResolutionReviewCriteria, "\n- ")
		if len([]rune(p.Description)) > 6000 {
			return nil
		}
	}
	if len(p.ResolveRoomIDs) > 0 {
		if p.Continuation != nil {
			return nil
		}
		for i, id := range p.ResolveRoomIDs {
			if !db.IsValidUUID(id) {
				return nil
			}
			p.ResolveRoomIDs[i] = strings.ToLower(strings.TrimSpace(id))
		}
		p.ActionNote = "Resolve these Inbox rooms: " + strings.Join(p.ResolveRoomIDs, ", ")
		if len(p.ResolutionReviewCriteria) > 0 {
			p.ActionNote = "Periksa arsip yang sudah tercatat dan tuntaskan task terkait jika buktinya lengkap. Status percakapan tidak diubah."
		} else if p.ResolutionTaskID != "" {
			p.ActionNote += ". Task terkait dituntaskan setelah seluruh kriterianya terverifikasi."
		}
	}
	// A declared stage list must use the supported vocabulary. An invalid value
	// is rejected here rather than silently dropped, so a typo cannot quietly
	// turn "publish this" into "do not publish".
	if invalid := task.InvalidStages(p.RequiredStages); len(invalid) > 0 {
		return nil
	}
	p.RequiredStages = task.NormalizeStages(p.RequiredStages)
	if p.ExecutionCategory != "" {
		p.ExecutionCategory = task.NormalizeExecutionCategory(p.ExecutionCategory)
	}
	if p.ExecutionCategory == "" {
		p.ExecutionCategory = task.InferExecutionCategoryWithStages(p.Title, p.Description, p.RequiredStages)
	}
	return &p
}
func approvalAgentMatches(candidate, expected string) bool {
	return candidate == expected || expected == "" || candidate == "" || (isLegacyTurnAgent(candidate) && isLegacyTurnAgent(expected))
}

func (s *Server) persistedInboxPlan(ctx context.Context, room, owner, agent, id string) (*approvedInboxPlan, error) {
	store, ok := s.projectStudioRepo.(db.InboxRequestRepository)
	if !ok {
		return nil, errors.New("Approval storage is unavailable")
	}
	requests, err := store.ListInboxRequests(ctx, room)
	if err != nil {
		return nil, err
	}
	for _, q := range requests {
		if q.OwnerID != "" && q.OwnerID != owner {
			return nil, errors.New("Choose a completed plan from this conversation")
		}
	}
	messages, err := s.projectStudioRepo.ListMessagesByRoomID(ctx, room)
	if err != nil {
		return nil, err
	}
	var target *db.ProjectMessage
	alreadyApproved := false
	for i := range messages {
		m := &messages[i]
		if m.AuthorType == "user" {
			if decision := decodeApprovedInboxPlan(m.Content); decision != nil && decision.MessageID == id {
				alreadyApproved = true
			}
		}
		if m.ID == id && m.AuthorType == "agent" && (approvalAgentMatches(m.AuthorID, agent) || m.AuthorName == "Cuan Watchdog" || strings.HasPrefix(m.AuthorID, "system:")) {
			target = m
		}
	}
	if target == nil {
		return nil, errors.New("Choose a completed plan from this conversation")
	}
	p := parseInboxApprovalPlan(target.Content)
	if p == nil {
		return nil, errors.New("This message has no executable plan; ask the agent to clarify it")
	}
	if p.Continuation == nil {
		includeApprovalProposalAttachments(p, target)
	}
	if p.Continuation == nil {
		trusted := false
		for _, q := range requests {
			if q.ReplyID == id && q.OwnerID == owner && approvalAgentMatches(q.AgentID, agent) && q.State == "completed" {
				trusted = true
				break
			}
		}
		if !trusted {
			// Proactive system alerts (such as the Cuan storage watchdog) post proposal cards
			// autonomously without a prior user prompt. Verify message author authenticity.
			if target.AuthorType == "agent" && (target.AuthorName == "Cuan Watchdog" || target.AuthorID == "agent_cuan" || strings.HasPrefix(target.AuthorID, "system:")) {
				trusted = true
			}
		}
		if !trusted {
			return nil, errors.New("Choose a completed plan from this conversation")
		}
	}
	if err := validateInboxApprovalAttachments(owner, target, p.AttachmentIDs, messages); err != nil {
		return nil, err
	}
	// Replaying an accepted decision reads its existing receipt. Current
	// task state guards fresh approvals, not delivery retries after work
	// already advanced. Match the saved owner envelope and exact plan;
	// AcceptInboxRequest still enforces its canonical payload hash.
	accepted := false
	for _, q := range requests {
		if q.OwnerID != owner || !approvalAgentMatches(q.AgentID, agent) || q.RequestID != delegationMessageID("approve-plan:"+room+":"+id) {
			continue
		}
		message, readErr := s.projectStudioRepo.GetMessageByID(ctx, q.MessageID)
		if readErr != nil {
			return nil, readErr
		}
		if message == nil || message.RoomID != room || message.AuthorType != "user" {
			continue
		}
		if previous := decodeApprovedInboxPlan(message.Content); previous != nil && previous.MessageID == id {
			previousPlan := previous.Plan
			if previousPlan.Continuation == nil {
				includeApprovalProposalAttachments(&previousPlan, target)
			}
			a, _ := json.Marshal(previousPlan)
			b, _ := json.Marshal(p)
			accepted = bytes.Equal(a, b)
		}
	}
	if !accepted {
		if err := s.validateInboxContinuation(ctx, room, p); err != nil {
			return nil, err
		}
	}
	return &approvedInboxPlan{MessageID: id, Plan: *p, AlreadyApproved: alreadyApproved}, nil
}

// Files attached to the proposal itself are part of the exact plan the Owner
// reviews. Bind those files into the approved receipt so later task handoffs
// can carry them without importing unrelated attachments from earlier messages.
func includeApprovalProposalAttachments(plan *inboxApprovalPlan, proposal *db.ProjectMessage) {
	if plan == nil || proposal == nil || proposal.AuthorType != "agent" || parseInboxApprovalPlan(proposal.Content) == nil {
		return
	}
	_, directIDs := decodeAttachmentMessage(proposal.Content)
	if len(directIDs) == 0 {
		return
	}
	seen := make(map[string]bool, len(plan.AttachmentIDs)+len(directIDs))
	merged := make([]string, 0, len(plan.AttachmentIDs)+len(directIDs))
	for _, id := range append(append([]string(nil), plan.AttachmentIDs...), directIDs...) {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		merged = append(merged, id)
	}
	plan.AttachmentIDs = merged
}

func validateInboxApprovalAttachments(owner string, target *db.ProjectMessage, ids []string, messages []db.ProjectMessage) error {
	if len(ids) == 0 {
		return nil
	}
	if target == nil || owner == "" || len(ids) > maxInboxAttachmentReferences {
		return errors.New("The approved plan's conversation files could not be verified")
	}
	available := make(map[string]bool)
	for _, message := range messages {
		if message.ID != target.ID && !message.CreatedAt.Before(target.CreatedAt) {
			continue
		}
		_, refs := decodeAttachmentMessage(message.Content)
		for _, ref := range refs {
			available[ref] = true
		}
	}
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if !db.IsValidUUID(id) || seen[id] || !available[id] {
			return errors.New("The approved plan refers to a file that is not available in this conversation")
		}
		attachment, _, err := loadInboxAttachment(owner, id)
		if err != nil || attachment.ID != id {
			return errors.New("The approved plan refers to a file that is not available to this Owner")
		}
		seen[id] = true
	}
	return nil
}
func decodeInboxPlanDecision(content string) *approvedInboxPlan {
	if !strings.HasPrefix(content, attachmentEnvelope) {
		return nil
	}
	var m attachmentMessage
	if json.Unmarshal([]byte(strings.TrimPrefix(content, attachmentEnvelope)), &m) != nil {
		return nil
	}
	return m.Approval
}
func decodeApprovedInboxPlan(content string) *approvedInboxPlan {
	p := decodeInboxPlanDecision(content)
	if p != nil && p.Action != "" && p.Action != "approve" {
		return nil
	}
	return p
}

// The native receipt binds the decision to the exact accepted message.
func inboxPlanReceipt(q db.InboxRequest, message *db.ProjectMessage) *approvedInboxPlan {
	if message == nil || q.MessageID != message.ID || q.RoomID != message.RoomID ||
		message.AuthorType != "user" || message.AuthorID != "operator_user" ||
		q.CreatedAt.IsZero() || q.CreatedAt.After(time.Now()) {
		return nil
	}
	approval := decodeInboxPlanDecision(message.Content)
	if approval == nil || !db.IsValidUUID(approval.MessageID) || q.PayloadHash != fmt.Sprintf("%x", sha256.Sum256([]byte(message.Content))) {
		return nil
	}
	prefix := "approve-plan:"
	switch approval.Action {
	case "", "approve":
	case "defer":
		prefix = "defer-plan:"
	default:
		return nil
	}
	if q.RequestID != delegationMessageID(prefix+q.RoomID+":"+approval.MessageID) {
		return nil
	}
	return approval
}

func inboxResolutionApproval(q db.InboxRequest, message *db.ProjectMessage) *approvedInboxPlan {
	p := inboxPlanReceipt(q, message)
	if p == nil || p.Action == "defer" || p.Plan.Continuation != nil || len(p.Plan.ResolveRoomIDs) == 0 {
		return nil
	}
	return p
}

func approvedPlanDelegationPayload(plan *approvedInboxPlan, authorization string) inboxDelegation {
	d := inboxDelegation{Title: plan.Plan.Title, Description: plan.Plan.Description, ProjectID: plan.Plan.ProjectID, ProjectName: plan.Plan.ProjectName, AuthorizationID: authorization, RequiredStages: plan.Plan.RequiredStages, AllowPush: plan.Plan.AllowPush, AllowDeploy: plan.Plan.AllowDeploy, ReadOnlyRepository: plan.Plan.ReadOnlyRepository}
	if c := plan.Plan.Continuation; c != nil {
		d = inboxDelegation{TaskID: c.TaskID, ProjectID: plan.Plan.ProjectID, Revision: c.Revision, AuthorizationID: authorization}
	}
	return d
}

func inboxPlanDecisionContent(plan *approvedInboxPlan, text string) string {
	var ids []string
	if plan != nil && plan.Action != "defer" {
		ids = append(ids, plan.Plan.AttachmentIDs...)
	}
	raw, _ := json.Marshal(attachmentMessage{Text: text, Approval: plan, IDs: ids})
	return attachmentEnvelope + string(raw)
}

func approvedPlanDelegation(plan *approvedInboxPlan, authorization string) string {
	d := approvedPlanDelegationPayload(plan, authorization)
	raw, _ := json.Marshal(d)
	return fmt.Sprintf("```cuan-delegate\n%s\n```", raw)
}

func (s *Server) inboxApprovedPlan(ctx context.Context, q db.InboxRequest) (*approvedInboxPlan, error) {
	messages, err := s.projectStudioRepo.ListMessagesByRoomID(ctx, q.RoomID)
	if err != nil {
		return nil, err
	}
	for _, m := range messages {
		if m.ID == q.MessageID && m.AuthorType == "user" {
			plan := decodeInboxPlanDecision(m.Content)
			if plan != nil && plan.Action != "defer" {
				if plan.Plan.coordinatorResolution() && inboxResolutionApproval(q, &m) == nil {
					return nil, errors.New("Inbox resolution approval could not be verified")
				}
				if err := s.validateInboxContinuation(ctx, q.RoomID, &plan.Plan); err != nil {
					return nil, err
				}
			}
			return plan, nil
		}
	}
	return nil, nil
}

func normalizedApprovalText(text string) string {
	return strings.TrimSpace(strings.Trim(strings.ToLower(strings.TrimSpace(text)), ".!?,:;"))
}

func isBareApprovalAffirmation(clean string) bool {
	switch clean {
	case "approve", "approved", "approve this plan", "yes", "yes please", "go ahead", "go", "proceed",
		"gas", "gass", "gaskeun", "gas pol", "gas poll", "gas kuy",
		"setuju", "lanjut", "lanjutkan", "oke", "ok", "oke gas", "ok gas", "siap", "jalankan", "jalan":
		return true
	}
	return false
}

// isApprovalAffirmation is a pre-AI shortcut so a short, unambiguous reply can
// approve the immediately preceding plan card without waiting for the model.
// Main delegation no longer hard-rejects based on this word list (see 85d0ca20).
func hasApprovalNegation(clean string) bool {
	return strings.Contains(clean, "tapi") ||
		strings.Contains(clean, "namun") ||
		strings.Contains(clean, "jangan") ||
		strings.Contains(clean, "batal")
}

func isApprovalAffirmation(text string) bool {
	if strings.HasSuffix(strings.TrimSpace(text), "?") {
		return false
	}
	clean := normalizedApprovalText(text)
	if isBareApprovalAffirmation(clean) {
		return true
	}
	// Prefix and compound phrase matches (e.g. "setuju, gas sesuai rekomendasi", "gas aja")
	for _, prefix := range []string{"setuju", "gas ", "gass ", "gaskeun ", "oke gas", "ok gas", "lanjut ", "lanjutkan ", "jalankan "} {
		if strings.HasPrefix(clean, prefix) {
			return !hasApprovalNegation(clean)
		}
	}
	return false
}

// Short, unambiguous replies can approve the immediately preceding plan.
// Questions, attachments and replies after an intervening message remain chat.
func (s *Server) conversationalApprovalID(ctx context.Context, room, text string) string {
	if !isApprovalAffirmation(text) {
		return ""
	}
	messages, err := s.projectStudioRepo.ListMessagesByRoomID(ctx, room)
	if err != nil {
		return ""
	}
	var latest *db.ProjectMessage
	for i := range messages {
		m := &messages[i]
		if latest == nil || m.CreatedAt.After(latest.CreatedAt) || (m.CreatedAt.Equal(latest.CreatedAt) && m.ID > latest.ID) {
			latest = m
		}
	}
	if latest != nil && latest.AuthorType == "agent" {
		plan := parseInboxApprovalPlan(latest.Content)
		if plan != nil && (len(plan.ResolveRoomIDs) == 0 || isBareApprovalAffirmation(normalizedApprovalText(text))) {
			return latest.ID
		}
	}
	return ""
}
