package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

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
	activityAutoContinueStopped = "auto_continue_stopped"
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
	CompletedProjectIDs    []string `json:"completed_project_ids,omitempty"`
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
	CompletedProjectIDs    []string
	SeenFingerprints       []string
	SeenResultFingerprints []string
	CompletedTitles        []string
}

func remainingProjectIDs(allowed, completed []string) []string {
	out := make([]string, 0, len(allowed))
	for _, id := range allowed {
		if trimmed := strings.TrimSpace(id); trimmed != "" && !containsString(completed, trimmed) {
			out = append(out, trimmed)
		}
	}
	return out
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

func (s *Server) isAutoContinueStopped(ctx context.Context, rootTaskID string) bool {
	if s == nil || s.taskSvc == nil || s.taskSvc.Store() == nil || strings.TrimSpace(rootTaskID) == "" {
		return false
	}
	activities, err := s.taskSvc.Store().ListActivities(ctx, rootTaskID)
	if err != nil {
		return false
	}
	for _, act := range activities {
		if act != nil && act.ActivityType == activityAutoContinueStopped {
			return true
		}
	}
	return false
}

func (s *Server) stopAutoContinueForTask(ctx context.Context, rootTaskID, actor string) error {
	if s == nil || s.taskSvc == nil || s.taskSvc.Store() == nil || strings.TrimSpace(rootTaskID) == "" {
		return fmt.Errorf("auto-continue root task unavailable")
	}
	if s.isAutoContinueStopped(ctx, rootTaskID) {
		return nil
	}
	if strings.TrimSpace(actor) == "" {
		actor = "operator_user"
	}
	return s.taskSvc.Store().CreateActivity(ctx, &task.TaskActivity{
		ID:           delegationMessageID("auto-continue-stop:" + rootTaskID),
		TaskID:       rootTaskID,
		ActivityType: activityAutoContinueStopped,
		Author:       actor,
		Message:      "Auto-continue stopped by Owner.",
		CreatedAt:    time.Now().UTC(),
	})
}

type autoContinueSummary struct {
	Enabled    bool   `json:"enabled"`
	RootTaskID string `json:"root_task_id"`
	RootGoal   string `json:"root_goal,omitempty"`
	Step       int    `json:"step"`
	MaxSteps   int    `json:"max_steps"`
}

func (s *Server) roomAutoContinueSummary(ctx context.Context, roomID string) *autoContinueSummary {
	if s == nil || s.taskSvc == nil || s.taskSvc.Store() == nil || strings.TrimSpace(roomID) == "" {
		return nil
	}
	tasks, err := s.taskSvc.Store().ListTasks(ctx, task.TaskFilter{SourceRoomID: roomID})
	if err != nil || len(tasks) == 0 {
		return nil
	}
	// Only inspect active tasks (queued/doing/review) plus the single newest task
	// so historical done tasks never trigger unbounded GetTaskDetail N+1 queries.
	sort.Slice(tasks, func(i, j int) bool {
		if tasks[i] == nil || tasks[j] == nil {
			return tasks[i] != nil
		}
		return tasks[i].UpdatedAt.After(tasks[j].UpdatedAt)
	})
	// Only inspect active tasks (queued/doing/review/blocked) so completed/cancelled
	// rooms do not show a stale Stop auto-continue button or trigger N+1 lookups.
	candidates := make([]*task.Task, 0, 4)
	for _, item := range tasks {
		if item == nil {
			continue
		}
		if item.Status != task.TaskStatusDone && item.Status != task.TaskStatusCancelled && item.Status != task.TaskStatusFailed {
			candidates = append(candidates, item)
			if len(candidates) >= 5 {
				break
			}
		}
	}
	var latest *autoContinueSummary
	var latestAt time.Time
	for _, item := range candidates {
		detail, err := s.taskSvc.GetTaskDetail(ctx, item.ID)
		if err != nil || detail == nil {
			continue
		}
		state := s.resolveAutoContinueState(ctx, detail)
		if !state.Enabled || state.RootTaskID == "" || state.Step >= state.MaxSteps {
			continue
		}
		if latest == nil || item.UpdatedAt.After(latestAt) || (item.UpdatedAt.Equal(latestAt) && state.Step > latest.Step) {
			latest = &autoContinueSummary{
				Enabled:    true,
				RootTaskID: state.RootTaskID,
				RootGoal:   strings.TrimSpace(state.RootPlan.Title),
				Step:       state.Step,
				MaxSteps:   state.MaxSteps,
			}
			latestAt = item.UpdatedAt
		}
	}
	return latest
}

func (s *Server) handleStopInboxAutoContinue(w http.ResponseWriter, r *http.Request) {
	ownerID := s.accountOwner(w, r)
	if ownerID == "" {
		return
	}
	if s.projectStudioRepo == nil || s.taskSvc == nil || s.taskSvc.Store() == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "Storage is unavailable")
		return
	}
	roomID := strings.TrimSpace(chi.URLParam(r, "id"))
	room, err := s.projectStudioRepo.GetRoomByID(r.Context(), roomID)
	if err != nil || room == nil {
		respondJSONError(w, http.StatusNotFound, "Conversation not found")
		return
	}
	tasks, err := s.taskSvc.Store().ListTasks(r.Context(), task.TaskFilter{SourceRoomID: roomID})
	if err != nil {
		respondJSONError(w, http.StatusServiceUnavailable, "Could not inspect room tasks")
		return
	}
	stoppedRoots := make([]string, 0)
	cancelledTasks := make([]string, 0)
	seen := make(map[string]bool)
	now := time.Now().UTC()
	for _, item := range tasks {
		if item == nil {
			continue
		}
		detail, err := s.taskSvc.GetTaskDetail(r.Context(), item.ID)
		if err != nil || detail == nil {
			continue
		}
		state := s.resolveAutoContinueState(r.Context(), detail)
		if state.Enabled && state.RootTaskID != "" && !seen[state.RootTaskID] {
			seen[state.RootTaskID] = true
			if err := s.stopAutoContinueForTask(r.Context(), state.RootTaskID, ownerID); err != nil {
				respondJSONError(w, http.StatusInternalServerError, "Could not stop auto-continue")
				return
			}
			stoppedRoots = append(stoppedRoots, state.RootTaskID)
		}
		// Clicking "Hentikan" in Inbox must stop active execution too, not only
		// future chained tasks. Otherwise the UI shows stopped while the running
		// attempt keeps looping.
		hasActiveAttempt := detail.LatestAttempt != nil && (detail.LatestAttempt.Status == task.AttemptStatusRunning || detail.LatestAttempt.Status == task.AttemptStatusQueued)
		cancelledLaunches, _ := s.taskSvc.CancelLaunches(r.Context(), item.ID, now)
		if !hasActiveAttempt && cancelledLaunches == 0 {
			continue
		}
		att, cancelErr := s.taskSvc.CancelTask(r.Context(), item.ID, ownerID)
		if cancelErr != nil && !errors.Is(cancelErr, task.ErrAttemptNotFound) && !errors.Is(cancelErr, task.ErrInvalidTaskInput) {
			log.Printf("[auto-continue-stop] task=%s cancel failed: %v", item.ID, cancelErr)
			continue
		}
		cancelled := task.TaskStatusCancelled
		if _, uErr := s.taskSvc.UpdateTask(r.Context(), item.ID, ownerID, task.UpdateTaskRequest{Status: &cancelled}); uErr != nil {
			log.Printf("[auto-continue-stop] task=%s status=cancelled failed: %v", item.ID, uErr)
		}
		if s.projectStudioRepo != nil {
			_ = s.projectStudioRepo.UpdateTaskStatus(r.Context(), item.ID, "cancelled")
		}
		if s.runnerSupervisor != nil && att != nil {
			s.runnerSupervisor.CancelAttempt(att.ID)
		}
		if s.runnerSvc != nil && att != nil {
			_ = s.runnerSvc.CancelAttempt(r.Context(), att.ID)
		}
		if s.terminalManager != nil {
			_ = s.terminalManager.CloseSession(item.ID)
			if att != nil && att.ID != "" && att.ID != item.ID {
				_ = s.terminalManager.CloseSession(att.ID)
			}
		}
		_ = s.taskSvc.FinishTaskLaunches(r.Context(), item.ID, "cancelled")
		s.resetDedicatedProjectTerminalOnCancel(detail, att)
		cancelledTasks = append(cancelledTasks, item.ID)
	}
	if len(cancelledTasks) > 0 {
		s.kickTaskLaunches()
	}
	s.publishInbox(roomID)
	respondJSON(w, http.StatusOK, map[string]any{
		"room_id":            roomID,
		"stopped":            len(stoppedRoots) > 0 || len(cancelledTasks) > 0,
		"root_task_ids":      stoppedRoots,
		"cancelled_task_ids": cancelledTasks,
	})
}

func (s *Server) resolveAutoContinueState(ctx context.Context, d *task.TaskDetailResponse) autoContinueState {
	if s == nil || d == nil || s.projectStudioRepo == nil {
		return autoContinueState{}
	}
	// Child task inside an already-running auto-continue chain.
	if receipt := autoContinueReceiptForTask(d); receipt != nil {
		if s.isAutoContinueStopped(ctx, receipt.RootTaskID) {
			return autoContinueState{}
		}
		msg, err := s.projectStudioRepo.GetMessageByID(ctx, receipt.RootApprovalMessageID)
		if err != nil || msg == nil {
			return autoContinueState{}
		}
		plan := decodeApprovedInboxPlan(msg.Content)
		var rootPlan inboxApprovalPlan
		maxSteps := receipt.MaxSteps
		if plan != nil {
			if !plan.Plan.autoContinueEnabled() {
				return autoContinueState{}
			}
			rootPlan = plan.Plan
			if plan.Plan.MaxAutoSteps > 0 && plan.Plan.MaxAutoSteps <= maxAllowedAutoContinueSteps {
				maxSteps = plan.Plan.MaxAutoSteps
			}
		} else if msg.AuthorType != "user" || s.isCustomerRoom(ctx, msg.RoomID) {
			return autoContinueState{}
		} else {
			title := strings.TrimSpace(d.Title)
			if len(receipt.CompletedTitles) > 0 && strings.TrimSpace(receipt.CompletedTitles[0]) != "" {
				title = strings.TrimSpace(receipt.CompletedTitles[0])
			}
			rootPlan = inboxApprovalPlan{
				Title:             title,
				ProjectID:         receipt.ProjectID,
				ExecutionCategory: d.ExecutionCategory,
			}
		}
		if maxSteps <= 0 || maxSteps > maxAllowedAutoContinueSteps {
			maxSteps = defaultMaxAutoContinueSteps
		}
		reqID := strings.TrimSpace(receipt.RootApprovalRequestID)
		if reqID == "" {
			reqID = s.lookupApprovalRequestID(ctx, msg.RoomID, "", receipt.RootApprovalMessageID)
		}
		allowedProjects := resolveAllowedProjectIDs(receipt.ProjectID, receipt.AllowedProjectIDs)
		if len(allowedProjects) == 0 && plan != nil {
			allowedProjects = resolveAllowedProjectIDs(d.ProjectID, plan.Plan.AllowedProjectIDs)
		}
		return autoContinueState{
			Enabled:                true,
			RootApprovalMessageID:  receipt.RootApprovalMessageID,
			RootApprovalRequestID:  reqID,
			RootTaskID:             receipt.RootTaskID,
			Step:                   receipt.Step,
			MaxSteps:               maxSteps,
			RootPlan:               rootPlan,
			RootPolicy:             mergeRootPolicy(executionpolicy.FromInstructions(d.Instructions), rootPlan),
			AllowedProjectIDs:      allowedProjects,
			CompletedProjectIDs:    appendBoundedUnique(receipt.CompletedProjectIDs, strings.TrimSpace(d.ProjectID), maxTrackedAutoContinueItems),
			SeenFingerprints:       append([]string(nil), receipt.SeenFingerprints...),
			SeenResultFingerprints: append([]string(nil), receipt.SeenResultFingerprints...),
			CompletedTitles:        append([]string(nil), receipt.CompletedTitles...),
		}
	}
	// Root task created from either an Owner-approved plan or a direct Owner
	// delegation message (cuan-delegate) inside a non-customer room.
	if d.SourceMessageID == "" || s.isAutoContinueStopped(ctx, d.ID) {
		return autoContinueState{}
	}
	msg, err := s.projectStudioRepo.GetMessageByID(ctx, d.SourceMessageID)
	if err != nil || msg == nil {
		return autoContinueState{}
	}
	plan := decodeApprovedInboxPlan(msg.Content)
	var rootPlan inboxApprovalPlan
	maxSteps := defaultMaxAutoContinueSteps
	if plan != nil {
		if !plan.Plan.autoContinueEnabled() {
			return autoContinueState{}
		}
		rootPlan = plan.Plan
		if plan.Plan.MaxAutoSteps > 0 && plan.Plan.MaxAutoSteps <= maxAllowedAutoContinueSteps {
			maxSteps = plan.Plan.MaxAutoSteps
		}
	} else if msg.AuthorType != "user" || s.isCustomerRoom(ctx, msg.RoomID) {
		return autoContinueState{}
	} else {
		goalTitle := strings.TrimSpace(d.Title)
		if content := strings.TrimSpace(msg.Content); content != "" {
			goalTitle = truncateProjectText(content, 200)
		}
		rootPlan = inboxApprovalPlan{
			Title:             goalTitle,
			Description:       strings.TrimSpace(d.Summary),
			ProjectID:         d.ProjectID,
			ExecutionCategory: d.ExecutionCategory,
		}
	}
	// If this task was created separately inside a room that already has an
	// active Owner-approved root goal (for example after switching projects
	// dracin-api -> dracin -> termapi), inherit that room's root goal so
	// auto-continue does not silently drop on project handoffs.
	if inherited := s.resolveRoomRootAutoContinueState(ctx, d); inherited.Enabled {
		return inherited
	}
	rootFP := autoContinueProposalFingerprint(d.ProjectID, rootPlan.Title, rootPlan.Description)
	return autoContinueState{
		Enabled:               true,
		RootApprovalMessageID: d.SourceMessageID,
		RootApprovalRequestID: s.lookupApprovalRequestID(ctx, msg.RoomID, "", d.SourceMessageID),
		RootTaskID:            d.ID,
		Step:                  1,
		MaxSteps:              maxSteps,
		RootPlan:              rootPlan,
		RootPolicy:            mergeRootPolicy(executionpolicy.FromInstructions(d.Instructions), rootPlan),
		AllowedProjectIDs:     resolveAllowedProjectIDs(d.ProjectID, rootPlan.AllowedProjectIDs),
		CompletedProjectIDs:   appendBoundedUnique(nil, strings.TrimSpace(d.ProjectID), maxTrackedAutoContinueItems),
		SeenFingerprints:      []string{rootFP},
	}
}

func (s *Server) resolveRoomRootAutoContinueState(ctx context.Context, d *task.TaskDetailResponse) autoContinueState {
	if s == nil || d == nil || s.taskSvc == nil || s.projectStudioRepo == nil {
		return autoContinueState{}
	}
	roomID := strings.TrimSpace(d.SourceRoomID)
	if roomID == "" || s.isCustomerRoom(ctx, roomID) {
		return autoContinueState{}
	}
	rows, err := s.taskSvc.ListTasks(ctx, task.TaskFilter{SourceRoomID: roomID})
	if err != nil || len(rows) <= 1 {
		return autoContinueState{}
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if !rows[i].CreatedAt.Equal(rows[j].CreatedAt) {
			return rows[i].CreatedAt.Before(rows[j].CreatedAt)
		}
		return rows[i].ID < rows[j].ID
	})
	var rootTask *task.TaskItemResponse
	var rootPlan inboxApprovalPlan
	var rootMsg *db.ProjectMessage
	completedProjects := make([]string, 0, len(rows))
	completedTitles := make([]string, 0, len(rows))
	seenFPs := make([]string, 0, len(rows))
	step := 0
	for _, row := range rows {
		if s.isAutoContinueStopped(ctx, row.ID) {
			return autoContinueState{}
		}
		if row.Status == task.TaskStatusDone || row.ID == d.ID {
			completedProjects = appendBoundedUnique(completedProjects, strings.TrimSpace(row.ProjectID), maxTrackedAutoContinueItems)
		}
		if row.Status == task.TaskStatusDone && strings.TrimSpace(row.Title) != "" {
			completedTitles = appendBoundedUnique(completedTitles, strings.TrimSpace(row.Title), maxTrackedAutoContinueItems)
		}
		if row.Status == task.TaskStatusDone || row.Status == task.TaskStatusDoing || row.Status == task.TaskStatusReview || row.ID == d.ID {
			step++
		}
		if rootTask == nil && row.SourceMessageID != "" {
			msg, e := s.projectStudioRepo.GetMessageByID(ctx, row.SourceMessageID)
			if e != nil || msg == nil {
				continue
			}
			if plan := decodeApprovedInboxPlan(msg.Content); plan != nil && plan.Plan.autoContinueEnabled() {
				rootTask = row
				rootPlan = plan.Plan
				rootMsg = msg
			}
		}
	}
	if rootTask == nil || rootTask.ID == d.ID || rootMsg == nil {
		return autoContinueState{}
	}
	maxSteps := defaultMaxAutoContinueSteps
	if rootPlan.MaxAutoSteps > 0 && rootPlan.MaxAutoSteps <= maxAllowedAutoContinueSteps {
		maxSteps = rootPlan.MaxAutoSteps
	}
	if step < 1 {
		step = 1
	}
	seenFPs = appendBoundedUnique(seenFPs, autoContinueProposalFingerprint(rootTask.ProjectID, rootPlan.Title, rootPlan.Description), maxTrackedAutoContinueItems)
	seenFPs = appendBoundedUnique(seenFPs, autoContinueProposalFingerprint(d.ProjectID, d.Title, d.Summary), maxTrackedAutoContinueItems)
	return autoContinueState{
		Enabled:               true,
		RootApprovalMessageID: rootTask.SourceMessageID,
		RootApprovalRequestID: s.lookupApprovalRequestID(ctx, roomID, "", rootTask.SourceMessageID),
		RootTaskID:            rootTask.ID,
		Step:                  step,
		MaxSteps:              maxSteps,
		RootPlan:              rootPlan,
		RootPolicy:            mergeRootPolicy(executionpolicy.FromInstructions(d.Instructions), rootPlan),
		AllowedProjectIDs:     resolveAllowedProjectIDs(rootTask.ProjectID, rootPlan.AllowedProjectIDs),
		CompletedProjectIDs:   completedProjects,
		SeenFingerprints:      seenFPs,
		CompletedTitles:       completedTitles,
	}
}

// autoContinueAllowed enforces structural capability boundaries on any
// automatically chained follow-up step: target must be a valid project, no
// coordinator room resolution, and no privilege escalation beyond the
// Owner-approved root plan. In Cuan's single-Owner workspace the SM already has
// access to every registered project; allowed_project_ids is only progress
// tracking metadata (for remaining_project_ids), never an access wall.
func autoContinueAllowed(rootPolicy executionpolicy.PublicationPolicy, next inboxApprovalPlan) bool {
	if next.coordinatorResolution() || next.Continuation != nil {
		return false
	}
	if strings.TrimSpace(next.ProjectID) == "" {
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
	// Normalize project_id when the model only supplied project_name matching any registered project.
	if strings.TrimSpace(nextPlan.ProjectID) == "" && strings.TrimSpace(nextPlan.ProjectName) != "" && s.projectSvc != nil {
		targetName := strings.TrimSpace(nextPlan.ProjectName)
		if resolved, err := s.projectSvc.Get(ctx, d.ProjectID); err == nil && resolved != nil {
			if strings.EqualFold(targetName, strings.TrimSpace(resolved.Name)) ||
				strings.EqualFold(targetName, strings.TrimSpace(resolved.ID)) {
				nextPlan.ProjectID = resolved.ID
			}
		}
		if strings.TrimSpace(nextPlan.ProjectID) == "" {
			if projects, err := s.projectSvc.List(ctx); err == nil {
				for _, p := range projects {
					if strings.EqualFold(targetName, strings.TrimSpace(p.Name)) ||
						strings.EqualFold(targetName, strings.TrimSpace(p.ID)) {
						nextPlan.ProjectID = p.ID
						break
					}
				}
			}
		}
	}
	if !autoContinueAllowed(state.RootPolicy, *nextPlan) {
		return output, false
	}
	targetProjectID := strings.TrimSpace(nextPlan.ProjectID)
	if targetProjectID == "" {
		targetProjectID = d.ProjectID
	}
	if targetProjectID != d.ProjectID && s.projectSvc != nil {
		if resolved, err := s.projectSvc.Get(ctx, targetProjectID); err != nil || resolved == nil {
			return output, false
		}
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
		CompletedProjectIDs:    appendBoundedUnique(state.CompletedProjectIDs, strings.TrimSpace(d.ProjectID), maxTrackedAutoContinueItems),
		SeenFingerprints:       nextSeen,
		SeenResultFingerprints: nextSeenResults,
		CompletedTitles:        nextTitles,
	})
	if err := s.taskSvc.Store().CreateActivity(ctx, &task.TaskActivity{
		ID:           delegationMessageID(key + ":lineage"),
		TaskID:       created.ID,
		ActivityType: activityAutoContinueChain,
		Author:       "coordinator",
		Message:      string(receiptBytes),
		CreatedAt:    now,
	}); err != nil {
		log.Printf("[auto-continue] task=%s create lineage activity failed: %v", created.ID, err)
	}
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
		if err := s.projectStudioRepo.UpdateMessage(ctx, stored); err != nil {
			log.Printf("[auto-continue] message=%s update failed: %v", inputMsgID, err)
		}
	}
	return result, true
}
