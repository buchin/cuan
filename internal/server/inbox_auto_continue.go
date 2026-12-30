package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/executionpolicy"
	"github.com/buchin/cuan/internal/task"
)

const (
	// High safety fuse only; real stopping signals are capability gates,
	// Owner-only inputs, and duplicate-step / no-progress loop detection.
	defaultMaxAutoContinueSteps = 30
	maxAllowedAutoContinueSteps = 100
	maxTrackedAutoContinueItems = 30
	activityAutoContinueChain   = "auto_continue_chain"
)

type autoContinueChainReceipt struct {
	RootApprovalMessageID  string   `json:"root_approval_message_id"`
	RootApprovalRequestID  string   `json:"root_approval_request_id,omitempty"`
	RootTaskID             string   `json:"root_task_id"`
	ParentTaskID           string   `json:"parent_task_id"`
	Step                   int      `json:"step"`
	MaxSteps               int      `json:"max_steps"`
	ProjectID              string   `json:"project_id"`
	AllowedProjectIDs      []string `json:"allowed_project_ids,omitempty"`
	SeenFingerprints       []string `json:"seen_fingerprints,omitempty"`
	SeenResultFingerprints []string `json:"seen_result_fingerprints,omitempty"`
	CompletedTitles        []string `json:"completed_titles,omitempty"`
}

type autoContinueState struct {
	Enabled                bool
	RootApprovalMessageID  string
	RootApprovalRequestID  string
	RootTaskID             string
	Step                   int
	MaxSteps               int
	RootPlan               inboxApprovalPlan
	RootPolicy             executionpolicy.PublicationPolicy
	AllowedProjectIDs      []string
	SeenFingerprints       []string
	SeenResultFingerprints []string
	CompletedTitles        []string
}

func resolveAllowedProjectIDs(rootProjectID string, declared []string) []string {
	out := make([]string, 0, len(declared)+1)
	if r := strings.TrimSpace(rootProjectID); r != "" {
		out = append(out, r)
	}
	for _, id := range declared {
		if trimmed := strings.TrimSpace(id); trimmed != "" && !containsString(out, trimmed) {
			out = append(out, trimmed)
		}
	}
	return out
}

func autoContinueProposalFingerprint(projectID, title, description string) string {
	norm := func(s string) string {
		return strings.Join(strings.Fields(strings.ToLower(strings.TrimSpace(s))), " ")
	}
	payload := norm(projectID) + "\x00" + norm(title) + "\x00" + norm(description)
	sum := sha256.Sum256([]byte(payload))
	return fmt.Sprintf("%x", sum[:8])
}

func autoContinueResultFingerprint(d *task.TaskDetailResponse) string {
	if d == nil {
		return ""
	}
	summary := strings.Join(strings.Fields(strings.ToLower(strings.TrimSpace(d.Summary))), " ")
	var deliverables []string
	for _, item := range d.Deliverables {
		if v := strings.ToLower(strings.TrimSpace(item)); v != "" {
			deliverables = append(deliverables, v)
		}
	}
	sort.Strings(deliverables)
	if summary == "" && len(deliverables) == 0 {
		return ""
	}
	payload := strings.TrimSpace(d.ProjectID) + "\x00" + string(d.Status) + "\x00" + strings.Join(deliverables, "\x1f") + "\x00" + summary
	sum := sha256.Sum256([]byte(payload))
	return fmt.Sprintf("%x", sum[:8])
}

func appendBoundedUnique(items []string, value string, limit int) []string {
	out := append([]string(nil), items...)
	if value != "" && !containsString(out, value) {
		out = append(out, value)
	}
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out
}

func containsString(items []string, target string) bool {
	for _, item := range items {
		if item == target {
			return true
		}
	}
	return false
}

func autoContinueReceiptForTask(d *task.TaskDetailResponse) *autoContinueChainReceipt {
	if d == nil {
		return nil
	}
	for i := len(d.Activities) - 1; i >= 0; i-- {
		act := d.Activities[i]
		if act == nil || act.ActivityType != activityAutoContinueChain || act.Author != "coordinator" {
			continue
		}
		var receipt autoContinueChainReceipt
		if json.Unmarshal([]byte(act.Message), &receipt) == nil && receipt.RootApprovalMessageID != "" && receipt.MaxSteps > 0 {
			return &receipt
		}
	}
	return nil
}

func mergeRootPolicy(base executionpolicy.PublicationPolicy, plan inboxApprovalPlan) executionpolicy.PublicationPolicy {
	policy := base
	if plan.ReadOnlyRepository != nil && *plan.ReadOnlyRepository {
		policy.ReadOnlyRepository = true
		policy.DenyPush = true
		policy.DenyDeploy = true
	}
	if plan.AllowPush != nil && !*plan.AllowPush {
		policy.DenyPush = true
	}
	if plan.AllowDeploy != nil && !*plan.AllowDeploy {
		policy.DenyDeploy = true
	}
	return policy
}

func (s *Server) lookupApprovalRequestID(ctx context.Context, roomID, ownerID, messageID string) string {
	store, ok := s.projectStudioRepo.(db.InboxRequestRepository)
	if !ok || roomID == "" || messageID == "" {
		return ""
	}
	requests, err := store.ListInboxRequests(ctx, roomID)
	if err != nil {
		return ""
	}
	for _, req := range requests {
		if req.MessageID == messageID && (ownerID == "" || req.OwnerID == ownerID) &&
			req.State != "cancelled" && req.State != "canceled" && req.State != "cancelling" {
			return req.RequestID
		}
	}
	return ""
}

func (s *Server) resolveAutoContinueState(ctx context.Context, d *task.TaskDetailResponse) autoContinueState {
	if s == nil || d == nil || s.projectStudioRepo == nil {
		return autoContinueState{}
	}
	// Child task inside an already-running auto-continue chain.
	if receipt := autoContinueReceiptForTask(d); receipt != nil {
		msg, err := s.projectStudioRepo.GetMessageByID(ctx, receipt.RootApprovalMessageID)
		if err != nil || msg == nil {
			return autoContinueState{}
		}
		plan := decodeApprovedInboxPlan(msg.Content)
		if plan == nil || !plan.Plan.AutoContinueUntilGate {
			return autoContinueState{}
		}
		maxSteps := plan.Plan.MaxAutoSteps
		if maxSteps <= 0 || maxSteps > maxAllowedAutoContinueSteps {
			maxSteps = defaultMaxAutoContinueSteps
		}
		reqID := strings.TrimSpace(receipt.RootApprovalRequestID)
		if reqID == "" {
			reqID = s.lookupApprovalRequestID(ctx, msg.RoomID, "", receipt.RootApprovalMessageID)
		}
		allowedProjects := resolveAllowedProjectIDs(receipt.ProjectID, receipt.AllowedProjectIDs)
		if len(allowedProjects) == 0 {
			allowedProjects = resolveAllowedProjectIDs(d.ProjectID, plan.Plan.AllowedProjectIDs)
		}
		return autoContinueState{
			Enabled:                true,
			RootApprovalMessageID:  receipt.RootApprovalMessageID,
			RootApprovalRequestID:  reqID,
			RootTaskID:             receipt.RootTaskID,
			Step:                   receipt.Step,
			MaxSteps:               maxSteps,
			RootPlan:               plan.Plan,
			RootPolicy:             mergeRootPolicy(executionpolicy.FromInstructions(d.Instructions), plan.Plan),
			AllowedProjectIDs:      allowedProjects,
			SeenFingerprints:       append([]string(nil), receipt.SeenFingerprints...),
			SeenResultFingerprints: append([]string(nil), receipt.SeenResultFingerprints...),
			CompletedTitles:        append([]string(nil), receipt.CompletedTitles...),
		}
	}
	// Root task created directly from an Owner-approved plan.
	if d.SourceMessageID == "" {
		return autoContinueState{}
	}
	msg, err := s.projectStudioRepo.GetMessageByID(ctx, d.SourceMessageID)
	if err != nil || msg == nil {
		return autoContinueState{}
	}
	plan := decodeApprovedInboxPlan(msg.Content)
	if plan == nil || !plan.Plan.AutoContinueUntilGate {
		return autoContinueState{}
	}
	maxSteps := plan.Plan.MaxAutoSteps
	if maxSteps <= 0 || maxSteps > maxAllowedAutoContinueSteps {
		maxSteps = defaultMaxAutoContinueSteps
	}
	rootFP := autoContinueProposalFingerprint(d.ProjectID, plan.Plan.Title, plan.Plan.Description)
	return autoContinueState{
		Enabled:               true,
		RootApprovalMessageID: d.SourceMessageID,
		RootApprovalRequestID: s.lookupApprovalRequestID(ctx, msg.RoomID, "", d.SourceMessageID),
		RootTaskID:            d.ID,
		Step:                  1,
		MaxSteps:              maxSteps,
		RootPlan:              plan.Plan,
		RootPolicy:            mergeRootPolicy(executionpolicy.FromInstructions(d.Instructions), plan.Plan),
		AllowedProjectIDs:     resolveAllowedProjectIDs(d.ProjectID, plan.Plan.AllowedProjectIDs),
		SeenFingerprints:      []string{rootFP},
	}
}

// autoContinueAllowed enforces structural capability boundaries on any
// automatically chained follow-up step: target project must be explicitly
// within the Owner-approved allowed_project_ids, no coordinator room
// resolution, and no privilege escalation beyond the Owner-approved root plan.
func autoContinueAllowed(rootProjectID string, allowedProjectIDs []string, rootPolicy executionpolicy.PublicationPolicy, next inboxApprovalPlan) bool {
	if next.coordinatorResolution() || next.Continuation != nil {
		return false
	}
	targetProjectID := strings.TrimSpace(next.ProjectID)
	allowed := resolveAllowedProjectIDs(rootProjectID, allowedProjectIDs)
	if targetProjectID == "" || !containsString(allowed, targetProjectID) {
		return false
	}
	// Never escalate push, deploy, or read-only repository boundaries.
	if rootPolicy.ReadOnlyRepository {
		if next.ReadOnlyRepository != nil && !*next.ReadOnlyRepository {
			return false
		}
		if next.ExecutionCategory == task.ExecutionCategoryCode {
			return false
		}
	}
	if rootPolicy.DenyPush && next.AllowPush != nil && *next.AllowPush {
		return false
	}
	if rootPolicy.DenyDeploy && next.AllowDeploy != nil && *next.AllowDeploy {
		return false
	}
	return true
}

func (s *Server) maybeAutoContinueAfterDone(ctx context.Context, q db.InboxRequest, d *task.TaskDetailResponse, output string) (string, bool) {
	if s == nil || d == nil || s.isCustomerRoom(ctx, q.RoomID) || !strings.Contains(output, "```cuan-approval") {
		return output, false
	}
	state := s.resolveAutoContinueState(ctx, d)
	if !state.Enabled || state.Step >= state.MaxSteps {
		return output, false
	}
	if d.Status != task.TaskStatusDone || d.LatestAttempt == nil || d.LatestAttempt.Status != task.AttemptStatusSucceeded || d.LatestAttempt.CancelRequested || d.LatestAttempt.CanceledAt != nil {
		return output, false
	}
	cleanBody, _ := splitInboxApproval("agent", output)
	nextPlan := parseInboxApprovalPlan(output)
	if nextPlan == nil {
		return output, false
	}
	// Normalize project_id when the model only supplied project_name matching the bound project.
	if strings.TrimSpace(nextPlan.ProjectID) == "" && strings.TrimSpace(nextPlan.ProjectName) != "" && s.projectSvc != nil {
		if resolved, err := s.projectSvc.Get(ctx, d.ProjectID); err == nil && resolved != nil {
			if strings.EqualFold(strings.TrimSpace(nextPlan.ProjectName), strings.TrimSpace(resolved.Name)) ||
				strings.EqualFold(strings.TrimSpace(nextPlan.ProjectName), strings.TrimSpace(resolved.ID)) {
				nextPlan.ProjectID = resolved.ID
			}
		}
	}
	if !autoContinueAllowed(d.ProjectID, state.AllowedProjectIDs, state.RootPolicy, *nextPlan) {
		return output, false
	}
	targetProjectID := strings.TrimSpace(nextPlan.ProjectID)
	if targetProjectID == "" {
		targetProjectID = d.ProjectID
	}
	nextFP := autoContinueProposalFingerprint(targetProjectID, nextPlan.Title, nextPlan.Description)
	if containsString(state.SeenFingerprints, nextFP) {
		// No-progress loop guard: stop immediately if the exact same step is proposed again.
		return output, false
	}
	resultFP := autoContinueResultFingerprint(d)
	if resultFP != "" && containsString(state.SeenResultFingerprints, resultFP) {
		// Structural no-progress guard: stop immediately if this step produced the
		// exact same outcome state (summary + deliverables) as an earlier step.
		return output, false
	}
	nextSeen := appendBoundedUnique(state.SeenFingerprints, nextFP, maxTrackedAutoContinueItems)
	nextSeenResults := appendBoundedUnique(state.SeenResultFingerprints, resultFP, maxTrackedAutoContinueItems)
	nextTitles := appendBoundedUnique(state.CompletedTitles, strings.TrimSpace(d.Title), maxTrackedAutoContinueItems)
	store, ok := s.projectStudioRepo.(db.InboxRequestRepository)
	if !ok {
		return output, false
	}
	nextStep := state.Step + 1
	key := fmt.Sprintf("auto-continue:%s:%d", state.RootApprovalMessageID, nextStep)
	requestID, inputMsgID := delegationMessageID(key), delegationMessageID(key+":input")
	now := time.Now().UTC()
	nextTitle := strings.TrimSpace(nextPlan.Title)
	if nextTitle == "" {
		return output, false
	}
	category := strings.TrimSpace(nextPlan.ExecutionCategory)
	if category == "" {
		category = d.ExecutionCategory
	}
	nextReq := db.InboxRequest{
		OwnerID:     q.OwnerID,
		AgentID:     q.AgentID,
		RoomID:      q.RoomID,
		RequestID:   requestID,
		MessageID:   inputMsgID,
		ReplyID:     inputMsgID,
		PayloadHash: requestID,
		State:       "completed",
		CreatedAt:   now,
		Deadline:    now.Add(10 * time.Minute),
	}
	msg := &db.ProjectMessage{
		ID:         inputMsgID,
		RoomID:     q.RoomID,
		AuthorType: "system",
		AuthorID:   "cuan_auto_continue",
		AuthorName: "Cuan",
		Content:    fmt.Sprintf("Langkah %d/%d selesai — lanjut otomatis ke **%s**.", state.Step, state.MaxSteps, nextTitle),
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	accepted, fresh, err := store.AcceptInboxRequest(ctx, nextReq, msg)
	if err != nil {
		return output, false
	}
	if accepted.OwnerID != q.OwnerID || accepted.RoomID != q.RoomID || accepted.MessageID != inputMsgID {
		return output, false
	}
	if accepted.State == "cancelled" || accepted.State == "canceled" || accepted.State == "cancelling" {
		return output, false
	}
	if !fresh {
		if existing, e := s.projectStudioRepo.GetMessageByID(ctx, inputMsgID); e == nil && existing != nil && existing.Content != "" {
			return existing.Content, true
		}
	}
	nextInstructions := executionpolicy.UpsertContract(
		fmt.Sprintf(
			"Cuan managed delegation v1.\nAuto-continue step: %d/%d (root approval: %s)\n%s\n\nPrevious step summary:\n%s",
			nextStep, state.MaxSteps, state.RootApprovalMessageID, strings.TrimSpace(nextPlan.Description), truncateProjectText(strings.TrimSpace(d.Summary), 1500),
		),
		!state.RootPolicy.DenyPush,
		!state.RootPolicy.DenyDeploy,
		state.RootPolicy.ReadOnlyRepository,
	)
	criteria := make([]task.DoDItem, 0, len(nextPlan.DoDChecklist))
	for _, item := range nextPlan.DoDChecklist {
		if text := strings.TrimSpace(item); text != "" {
			criteria = append(criteria, task.DoDItem{Text: text})
		}
	}
	created, err := s.taskSvc.CreateTaskFromMessage(ctx, q.OwnerID, inputMsgID, task.CreateTaskRequest{
		SourceRoomID:      q.RoomID,
		ProjectID:         targetProjectID,
		Title:             nextTitle,
		Instructions:      nextInstructions,
		AssignedAgent:     q.AgentID,
		ExecutionCategory: category,
		DoDChecklist:      criteria,
	})
	if err != nil || created == nil {
		return output, false
	}
	receiptBytes, _ := json.Marshal(autoContinueChainReceipt{
		RootApprovalMessageID:  state.RootApprovalMessageID,
		RootApprovalRequestID:  state.RootApprovalRequestID,
		RootTaskID:             state.RootTaskID,
		ParentTaskID:           d.ID,
		Step:                   nextStep,
		MaxSteps:               state.MaxSteps,
		ProjectID:              targetProjectID,
		AllowedProjectIDs:      state.AllowedProjectIDs,
		SeenFingerprints:       nextSeen,
		SeenResultFingerprints: nextSeenResults,
		CompletedTitles:        nextTitles,
	})
	_ = s.taskSvc.Store().CreateActivity(ctx, &task.TaskActivity{
		ID:           delegationMessageID(key + ":lineage"),
		TaskID:       created.ID,
		ActivityType: activityAutoContinueChain,
		Author:       "coordinator",
		Message:      string(receiptBytes),
		CreatedAt:    now,
	})
	_, _ = s.syncRoomTitleOnTaskCreated(ctx, q.RoomID, nextTitle, q.OwnerID)
	detail, err := s.taskSvc.GetTaskDetail(ctx, created.ID)
	if err != nil || detail == nil {
		return output, false
	}
	sourceRequestID := state.RootApprovalRequestID
	if sourceRequestID == "" {
		sourceRequestID = s.lookupApprovalRequestID(ctx, q.RoomID, q.OwnerID, state.RootApprovalMessageID)
	}
	if sourceRequestID == "" {
		return output, false
	}
	launchOutcome := s.startAuthorizedLaunch(ctx, accepted, detail, requestID, sourceRequestID, "")
	summary := strings.TrimSpace(cleanBody)
	var sb strings.Builder
	if summary != "" {
		sb.WriteString(summary)
		sb.WriteString("\n\n")
	}
	sb.WriteString(fmt.Sprintf("Langkah %d/%d selesai — lanjut otomatis ke **%s**.\n\n%s", state.Step, state.MaxSteps, nextTitle, launchOutcome))
	result := strings.TrimSpace(sb.String())
	if stored, e := s.projectStudioRepo.GetMessageByID(ctx, inputMsgID); e == nil && stored != nil {
		stored.Content = result
		stored.UpdatedAt = time.Now().UTC()
		_ = s.projectStudioRepo.UpdateMessage(ctx, stored)
	}
	return result, true
}
