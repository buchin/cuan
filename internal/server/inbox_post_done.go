package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"sort"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/project"
	cuanPrompt "github.com/buchin/cuan/internal/prompt"
	"github.com/buchin/cuan/internal/task"
)

const inboxPostDoneAuthorID = "cuan_post_done"

type inboxPostDoneKey struct{}
type inboxPostDoneTaskKey struct{}
type postDoneFallbackKey struct{}

const inboxPostDoneSchema = `{"type":"object","properties":{"reply":{"type":"string"},"topic_title":{"type":"string","maxLength":0},"action":{"anyOf":[{"type":"null"},{"type":"object","properties":{"kind":{"enum":["customer_reply"]},"payload":{"type":"object","properties":{"draft":{"type":"string"}},"required":["draft"],"additionalProperties":false}},"required":["kind","payload"],"additionalProperties":false},{"type":"object","properties":{"kind":{"enum":["approval"]},"payload":` + inboxApprovalPayloadSchema + `},"required":["kind","payload"],"additionalProperties":false},{"type":"object","properties":{"kind":{"enum":["prompt_choices"]},"payload":{"type":"object","properties":{"question":{"type":"string"},"multiple":{"type":"boolean"},"options":{"type":"array","items":` + inboxPromptOptionItemSchema + `}},"required":["options"],"additionalProperties":false}},"required":["kind","payload"],"additionalProperties":false}]}},"required":["reply","topic_title","action"],"additionalProperties":false}`

// sprintPlanningDirective is the single source of truth shared by both
// automatic post-done Sprint Planning and manual /plan turns so the Scrum
// Master behaves identically in either trigger.
const sprintPlanningDirective = `Run Sprint Planning grounded in the codebase, docs, git history, and snapshot (project_goal, project_board, recently_completed_tasks, open_rooms, brand_memory, focus).
- Sources & priority: Start from existing blocked/backlog items and any prior PO discussion/decisions (respect exclusions/deferrals; never reset to unrelated generic ideas). Never duplicate doing/queued work or re-offer items in recently_completed_tasks. If you cannot inspect the repo directly and the snapshot has fewer than 3 unaddressed items (and no focus/discussion already defines the sprint), propose or delegate one quick read-only discovery task (codebase, docs, git history vs this lifecycle) instead of returning a thin 1–2 item list.
- Mode: If focus/goal is set (e.g. "bikin MMP"), decompose right-sized steps end-to-end to ship it. Otherwise, scan the full digital product lifecycle (AARRR + Reliability/Security/Performance), fix the biggest current-stage bottleneck, skip healthy categories, and label future-scale prep honestly.
- Right-sizing: Split god scopes into shippable slices; bundle tiny ant scopes together. Include every genuinely valuable option (typically 4–8+ when value exists), ranked by impact.
- Format & tone: Write 1–2 short summary lines, then put all options in prompt_choices (multiple: true, 1-line plain-language "reason" each). Every option must name the concrete screen/feature, what is broken or missing today, and the visible result after it ships — so a non-developer pictures it immediately without asking "what does that mean?" (no technical jargon or internal component names).`

const inboxPostDoneInstruction = `You are the Cuan Coordinator woken up right after a linked task reached status "done".
For customer_room close-outs or when a sibling task is still active in the room, do NOT use tools — answer concisely from the supplied conversation history and completed task facts. When customer_room is false and no sibling task is active in the room, you may use read-only workspace/docs/git inspection tools for the Sprint Planning pass below.

Rules:
1. Check the original user/visitor intent in recent_conversation against the completed task outcome.
2. If customer_room is true and the conversation needs a customer-facing reply supported by verified findings, emit action kind "customer_reply" with payload {"draft": "..."} containing a concise, truthful ready-to-send customer reply in the customer's language. Never claim repairs or publication happened if only investigation ran, and never include /tasks/, /inbox/, code blocks, credentials, or internal logs in draft. Set reply to a brief internal summary for the owner.
3. Else if the completed findings reveal a concrete, high-value next task or remaining implementation gap that is NOT yet proposed (has_existing_followup_proposal is false) and genuinely needs owner authorization, emit action kind "approval" with a concise proposal payload (title, description, project_id/project_name, execution_category). Never auto-start work; keep scope concrete.
4. Otherwise (when the owner's intent for this task is fulfilled), write one concise, factual, readable close-out summary in reply using the user's language. When customer_room is false and no sibling task is currently active in the room: ` + sprintPlanningDirective + ` ` + nextOptionsQualityRule + ` Only set action to null if customer_room is true, a sibling task is still active in the room, or there is truly no grounded next step.
5. If deployment_receipt is present with health "healthy", treat it as the authoritative post-deploy state for release_sha. Worker summary/complete_note text captured before deployment_receipt.verified_at (such as "not yet deployed", "still 404 before deploy", or pre-deploy review gaps) describes the pre-deploy state and MUST NOT be reported as the current live production state. Also never contradict a newer deployment or trigger update already visible in recent_conversation (e.g. claiming "no release triggered" after the room already reported a triggered release). Never claim the release is incomplete or still failing unless there is post-deploy evidence recorded after deployment_receipt.verified_at; if a specific live check (like an optional env token or authenticated endpoint call) remains unverified after deploy, state that deployment succeeded and briefly note only that remaining check.
6. Set topic_title to "". Never invent facts outside the supplied evidence, and keep git/internal jargon, raw SHAs, deployment UUIDs, and audit dumps out of everyday PO replies unless requested — lead with done vs. not-done and the single next step (if any).
7. If auto_continue is present with enabled=true and step < max_steps, the Owner has already authorized autonomous continuation toward root_goal until a real gate. Keep root_goal (not just the latest subtask title) in view when deciding whether the goal is complete. When remaining_project_ids is non-empty, DO NOT stop to emit prompt_choices offering to handle those already-approved projects separately — emit action kind "approval" for the next concrete step in remaining_project_ids immediately so the server launches it automatically (even if an earlier project hit an access issue that only affects that one project). Never escalate a detail to the Owner as a decision gate if it can already be determined from existing sources (repository code, audit artifacts, migration blueprints, DNS records, or the legacy server). If a step could not read credentials that are already saved in another registered project's env (checked via get_project_environment), do not ask the Owner for them — emit the next step bound to that project's project_id so the runner injects them automatically. Never auto-launch speculative nice-to-have suggestions outside the Owner-approved goal. If root_goal is not yet complete, the latest step made concrete new progress (or remaining_project_ids is non-empty), and the next step targets a registered project needed for root_goal within the existing capability boundary (no new credentials from the Owner, no irreversible/live-traffic switch, no privilege escalation, and never a rephrased repeat of any step in completed_steps), emit action kind "approval" with that single concrete next step (title, description, project_id, execution_category) so the server launches it automatically without interrupting the Owner. Stop and emit a concise summary plus prompt_choices or an owner-decision approval whenever root_goal is complete, step >= max_steps, no concrete new progress was made and remaining_project_ids is empty, the same blocker repeats, or a real gate requires the Owner.`

func (s *Server) recentVisibleRoomExcerpt(ctx context.Context, roomID string, maxMessages int, maxBytes int) []map[string]string {
	if s == nil || s.projectStudioRepo == nil || roomID == "" || maxMessages <= 0 || maxBytes <= 0 {
		return nil
	}
	msgs, err := s.projectStudioRepo.ListMessagesByRoomID(ctx, roomID)
	if err != nil || len(msgs) == 0 {
		return nil
	}
	sort.SliceStable(msgs, func(i, j int) bool { return msgs[i].CreatedAt.Before(msgs[j].CreatedAt) })
	visible := visibleInboxMessages(msgs)
	if len(visible) == 0 {
		return nil
	}
	if len(visible) > maxMessages {
		visible = visible[len(visible)-maxMessages:]
	}
	out := make([]map[string]string, 0, len(visible))
	used := 0
	for i := len(visible) - 1; i >= 0; i-- {
		m := visible[i]
		if isSystemLifecycleNotice(m) {
			continue
		}
		display, _ := decodeAttachmentMessage(m.Content)
		display = strings.TrimSpace(display)
		if display == "" {
			continue
		}
		runes := []rune(display)
		if len(runes) > 1200 {
			display = string(runes[:1200]) + "…"
		}
		role := m.AuthorType
		if m.AuthorType == "user" && (strings.HasPrefix(m.AuthorName, "Visitor") || (m.AuthorID != "" && m.AuthorID != "operator_user" && m.AuthorName != "Owner" && m.AuthorName != "You")) {
			role = "visitor"
		}
		entry := map[string]string{"id": m.ID, "author": role, "content": display}
		raw, _ := json.Marshal(entry)
		if len(out) > 0 && used+len(raw) > maxBytes {
			break
		}
		used += len(raw)
		out = append(out, entry)
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

func isInboxPostDoneMessage(m *db.ProjectMessage) bool {
	return m != nil && m.AuthorType == "system" && m.AuthorID == inboxPostDoneAuthorID
}

func (s *Server) isInboxPostDoneRequest(ctx context.Context, q db.InboxRequest) bool {
	if s == nil || s.projectStudioRepo == nil || q.MessageID == "" {
		return false
	}
	m, err := s.projectStudioRepo.GetMessageByID(ctx, q.MessageID)
	return err == nil && m != nil && m.RoomID == q.RoomID && isInboxPostDoneMessage(m)
}

func inboxPostDoneTaskID(content string) string {
	for _, match := range inboxReviewTaskLink.FindAllStringSubmatch(content, -1) {
		if len(match) > 1 && match[1] != "" {
			return match[1]
		}
	}
	return ""
}

func postDoneHookKey(t *task.Task, detail *task.TaskDetailResponse) string {
	attemptKey := "no-attempt"
	if detail != nil && detail.LatestAttempt != nil && detail.LatestAttempt.ID != "" {
		attemptKey = detail.LatestAttempt.ID
	}
	return "task-post-done:" + t.ID + ":" + attemptKey
}

func (s *Server) hasTaskCompletionBubble(ctx context.Context, roomID, taskID string) bool {
	if s == nil || s.projectStudioRepo == nil || roomID == "" || taskID == "" {
		return false
	}
	msgID := delegationMessageID("task-completed-closing:" + taskID)
	if existing, err := s.projectStudioRepo.GetMessageByID(ctx, msgID); err == nil && existing != nil {
		return true
	}
	msgs, err := s.projectStudioRepo.ListMessagesByRoomID(ctx, roomID)
	if err != nil {
		return false
	}
	for _, m := range msgs {
		if m.ID == msgID || isVisibleAgentCompletionMessage(m, taskID) {
			return true
		}
	}
	return false
}

func (s *Server) postDoneRequestStatus(ctx context.Context, roomID, taskID string) (active bool, completedWithReply bool) {
	if s == nil || s.projectStudioRepo == nil || roomID == "" || taskID == "" {
		return false, false
	}
	reqRepo, ok := s.projectStudioRepo.(db.InboxRequestRepository)
	if !ok {
		return false, false
	}
	requests, err := reqRepo.ListInboxRequests(ctx, roomID)
	if err != nil {
		return false, false
	}
	taskMarker := "/tasks/" + taskID
	for _, req := range requests {
		if req.State == "cancelled" || req.State == "canceled" {
			continue
		}
		m, err := s.projectStudioRepo.GetMessageByID(ctx, req.MessageID)
		if err != nil || !isInboxPostDoneMessage(m) || !strings.Contains(m.Content, taskMarker) {
			continue
		}
		if req.State == "queued" || req.State == "running" || req.State == "cancelling" {
			return true, false
		}
		if req.State == "completed" && req.SafeError == "" {
			if reply, err := s.projectStudioRepo.GetMessageByID(ctx, req.ReplyID); err == nil && reply != nil && strings.TrimSpace(reply.Content) != "" {
				return false, true
			}
		}
	}
	return false, false
}

// queuePostDoneCoordinatorHook enqueues an idempotent coordinator turn when a
// task reaches "done" outside cuan_work_review (for example via watchdog, deploy
// coordinator, or CLI). It returns true when the hook owns the closing reply
// (queued, running, or already delivered), or false when the caller should fall
// back synchronously to deterministic PostTaskCompletionMessage.
func (s *Server) queuePostDoneCoordinatorHook(ctx context.Context, t *task.Task) bool {
	if s == nil || t == nil || t.ID == "" || t.SourceRoomID == "" || t.Status != task.TaskStatusDone {
		return false
	}
	if ctx != nil && ctx.Value(postDoneFallbackKey{}) != nil {
		return false
	}
	if s.projectStudioRepo == nil || s.taskSvc == nil || s.agentRepo == nil || !s.executesInbox() || s.inboxStopping.Load() {
		return false
	}
	if s.cfg != nil && s.cfg.Environment == "testing" {
		return false
	}
	reqRepo, ok := s.projectStudioRepo.(db.InboxRequestRepository)
	if !ok {
		return false
	}
	if s.hasTaskCompletionBubble(ctx, t.SourceRoomID, t.ID) {
		log.Printf("[post_done] skip hook task=%s room=%s reason=has_completion_bubble", t.ID, t.SourceRoomID)
		return true
	}

	detail, err := s.taskSvc.GetTaskDetail(ctx, t.ID)
	if err != nil || detail == nil {
		detail = &task.TaskDetailResponse{Task: *t}
	}
	if detail.Status != task.TaskStatusDone {
		return false
	}

	requests, err := reqRepo.ListInboxRequests(ctx, t.SourceRoomID)
	if err != nil {
		log.Printf("[post_done] ListInboxRequests failed task=%s room=%s: %v", t.ID, t.SourceRoomID, err)
		return false
	}

	key := postDoneHookKey(t, detail)
	requestID := delegationMessageID(key)
	for _, existing := range requests {
		if existing.RequestID != requestID {
			continue
		}
		switch existing.State {
		case "queued", "running", "cancelling":
			return true
		case "completed":
			if existing.SafeError == "" {
				if reply, err := s.projectStudioRepo.GetMessageByID(ctx, existing.ReplyID); err == nil && reply != nil && strings.TrimSpace(reply.Content) != "" {
					return true
				}
			}
			return false
		default:
			// Failed or interrupted: let deterministic PostTaskCompletionMessage recover immediately.
			return false
		}
	}

	ownerID, agentID := s.resolvePostDoneOrigin(ctx, detail, requests)
	if ownerID == "" || agentID == "" {
		return false
	}

	now := time.Now().UTC()
	q := db.InboxRequest{
		OwnerID:     ownerID,
		AgentID:     agentID,
		RoomID:      t.SourceRoomID,
		RequestID:   requestID,
		MessageID:   delegationMessageID(key + ":input"),
		ReplyID:     delegationMessageID(key + ":reply"),
		PayloadHash: requestID,
		State:       "queued",
		CreatedAt:   now,
		Deadline:    now.Add(10 * time.Minute),
	}
	content := fmt.Sprintf("Task completed: [%s](%s). Evaluate conversation intent and task findings.", t.Title, taskWebPath(t.ProjectID, t.ID))
	msg := &db.ProjectMessage{
		ID:         q.MessageID,
		RoomID:     q.RoomID,
		AuthorType: "system",
		AuthorID:   inboxPostDoneAuthorID,
		AuthorName: "Cuan",
		Content:    content,
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	if _, fresh, err := reqRepo.AcceptInboxRequest(ctx, q, msg); err == nil {
		if fresh {
			s.publishInbox(q.RoomID)
			s.kickInboxRoom(q.RoomID)
		}
		return true
	} else {
		log.Printf("[post_done] AcceptInboxRequest failed for task=%s room=%s req=%s: %v", t.ID, q.RoomID, q.RequestID, err)
	}
	return false
}

func (s *Server) resolvePostDoneOrigin(ctx context.Context, d *task.TaskDetailResponse, requests []db.InboxRequest) (ownerID, agentID string) {
	if d == nil {
		return "", ""
	}
	for _, r := range requests {
		if d.SourceMessageID != "" && (r.MessageID == d.SourceMessageID || matchMessageID(r.MessageID, d.SourceMessageID)) {
			if r.OwnerID != "" && r.AgentID != "" {
				return r.OwnerID, r.AgentID
			}
		}
	}
	if o, err := s.taskArtifactOwner(ctx, d); err == nil && o != "" {
		ownerID = o
	}
	if ownerID == "" {
		for _, r := range requests {
			if r.OwnerID != "" {
				ownerID = r.OwnerID
				break
			}
		}
	}
	if ownerID == "" {
		ownerID = "operator_user"
	}
	agentID = strings.TrimSpace(d.AssignedAgent)
	if agentID == "" && s.projectStudioRepo != nil && d.SourceRoomID != "" {
		if room, err := s.projectStudioRepo.GetRoomByID(ctx, d.SourceRoomID); err == nil && room != nil {
			agentID = roomAgentID(room.Topic)
		}
	}
	if agentID == "" {
		for _, r := range requests {
			if r.AgentID != "" {
				agentID = r.AgentID
				break
			}
		}
	}
	if agentID == "" {
		agentID = db.AgentIDCuan
	}
	return ownerID, agentID
}

func (s *Server) inboxPostDoneTurnPrompt(ctx context.Context, q db.InboxRequest) (prompt string, detail *task.TaskDetailResponse, handled bool) {
	if s == nil || s.projectStudioRepo == nil || s.taskSvc == nil {
		return "", nil, false
	}
	m, err := s.projectStudioRepo.GetMessageByID(ctx, q.MessageID)
	if err != nil || m == nil || m.RoomID != q.RoomID || !isInboxPostDoneMessage(m) {
		return "", nil, false
	}
	taskID := inboxPostDoneTaskID(m.Content)
	if taskID == "" {
		return "", nil, true
	}
	d, err := s.taskSvc.GetTaskDetail(ctx, taskID)
	if err != nil || d == nil || d.Status != task.TaskStatusDone {
		return "", d, true
	}
	if s.hasTaskCompletionBubble(ctx, q.RoomID, d.ID) {
		return "", d, true
	}

	reported := inboxReportEvidence(d)
	payload := map[string]any{
		"task_id":                        d.ID,
		"title":                          d.Title,
		"status":                         d.Status,
		"execution_category":             d.ExecutionCategory,
		"project_id":                     d.ProjectID,
		"registered_project":             s.registeredReviewProject(ctx, d),
		"customer_room":                  s.isCustomerRoom(ctx, q.RoomID),
		"has_existing_followup_proposal": s.hasExistingFollowupProposal(ctx, q.RoomID, d),
		"original_request":               truncateProjectText(project.TaskScopeInstructions(d.Instructions), 6000),
		"summary":                        truncateProjectText(reported.Summary, 4000),
		"complete_note":                  truncateProjectText(reported.Verification, 4000),
		"acceptance_checklist":           d.DoDChecklist,
		"recent_conversation":            s.recentVisibleRoomExcerpt(ctx, q.RoomID, 12, 8000),
	}
	if pub := s.inboxReviewPublication(ctx, d); pub != nil {
		payload["publication_context"] = pub
	}
	deploySHA, deployedAt, hasDeployed := latestHealthyDeploymentReceipt(d)
	assessment, assessmentAt, hasAssessment := reviewAssessmentWithTime(d, "")
	assessmentSuperseded := hasDeployed && hasAssessment && !deployedAt.IsZero() && assessmentAt.Before(deployedAt)
	if hasDeployed {
		receipt := map[string]any{
			"health":      "healthy",
			"release_sha": deploySHA,
		}
		if !deployedAt.IsZero() {
			receipt["verified_at"] = deployedAt.UTC().Format(time.RFC3339)
		}
		if assessmentSuperseded {
			receipt["supersedes_pre_deploy_review"] = true
		}
		if d.LatestAttempt != nil && d.LatestAttempt.FinishedAt != nil && !deployedAt.IsZero() && d.LatestAttempt.FinishedAt.Before(deployedAt) {
			receipt["summary_predates_deploy"] = true
		}
		payload["deployment_receipt"] = receipt
	}
	if hasAssessment && !assessmentSuperseded {
		payload["review_assessment"] = assessment
	}
	if len(d.Deliverables) > 0 {
		payload["deliverables"] = d.Deliverables
	}
	if auto := s.resolveAutoContinueState(ctx, d); auto.Enabled {
		entry := map[string]any{
			"enabled":                  true,
			"root_approval_message_id": auto.RootApprovalMessageID,
			"step":                     auto.Step,
			"max_steps":                auto.MaxSteps,
			"project_id":               d.ProjectID,
			"allowed_project_ids":      auto.AllowedProjectIDs,
			"read_only_repository":     auto.RootPolicy.ReadOnlyRepository,
			"allow_push":               !auto.RootPolicy.DenyPush,
			"allow_deploy":             !auto.RootPolicy.DenyDeploy,
		}
		if title := strings.TrimSpace(auto.RootPlan.Title); title != "" {
			goal := title
			if desc := truncateProjectText(strings.TrimSpace(auto.RootPlan.Description), 400); desc != "" {
				goal += " — " + desc
			}
			entry["root_goal"] = goal
		}
		if len(auto.CompletedTitles) > 0 {
			entry["completed_steps"] = auto.CompletedTitles
		}
		if rem := remainingProjectIDs(auto.AllowedProjectIDs, auto.CompletedProjectIDs); len(rem) > 0 {
			entry["remaining_project_ids"] = rem
		}
		payload["auto_continue"] = entry
	}
	if board := s.postDoneProjectBoardSnapshot(ctx, d.ProjectID, d.ID); len(board) > 0 {
		payload["project_board"] = board
	}
	if recentDone := s.recentDoneTasksSnapshot(ctx, d.ProjectID, d.ID); len(recentDone) > 0 {
		payload["recently_completed_tasks"] = recentDone
	}
	if goal := s.postDoneProjectGoal(ctx, d.ProjectID); goal != "" {
		payload["project_goal"] = goal
	}
	if openRooms := s.postDoneOpenRoomsSnapshot(ctx, q.RoomID); len(openRooms) > 0 {
		payload["open_rooms"] = openRooms
	}
	if brand := s.postDoneBrandMemorySnapshot(q.OwnerID); len(brand) > 0 {
		payload["brand_memory"] = brand
	}
	encoded, _ := json.Marshal(payload)
	return string(encoded), d, true
}

func (s *Server) postDoneProjectGoal(ctx context.Context, projectID string) string {
	if s == nil || s.projectSvc == nil || strings.TrimSpace(projectID) == "" {
		return ""
	}
	p, err := s.projectSvc.Get(ctx, projectID)
	if err != nil || p == nil {
		return ""
	}
	return truncateProjectText(strings.TrimSpace(project.SettingsFromMetadata(p.Metadata).Goal), 500)
}

func (s *Server) postDoneOpenRoomsSnapshot(ctx context.Context, excludeRoomID string) []map[string]string {
	if s == nil || s.projectStudioRepo == nil {
		return nil
	}
	rooms, err := s.projectStudioRepo.ListAllRooms(ctx)
	if err != nil || len(rooms) == 0 {
		return nil
	}
	var open []db.ProjectRoom
	for _, rm := range rooms {
		if rm.ID == excludeRoomID || rm.ResolvedAt != nil || strings.TrimSpace(rm.Title) == "" || roomAgentID(rm.Topic) == "" {
			continue
		}
		open = append(open, rm)
	}
	if len(open) == 0 {
		return nil
	}
	sort.Slice(open, func(i, j int) bool {
		return open[i].UpdatedAt.After(open[j].UpdatedAt)
	})
	if len(open) > 6 {
		open = open[:6]
	}
	out := make([]map[string]string, 0, len(open))
	for _, rm := range open {
		out = append(out, map[string]string{
			"room_id": rm.ID,
			"title":   truncateProjectText(strings.TrimSpace(rm.Title), 120),
			"updated": rm.UpdatedAt.UTC().Format("2006-01-02"),
		})
	}
	return out
}

func (s *Server) postDoneBrandMemorySnapshot(ownerID string) []map[string]string {
	if s == nil {
		return nil
	}
	owner := strings.TrimSpace(ownerID)
	if owner == "" {
		owner = "default"
	}
	profile, err := s.getTasteProfile(owner)
	if err != nil || len(profile.BrandItems) == 0 {
		return nil
	}
	const maxItems = 6
	out := make([]map[string]string, 0, min(len(profile.BrandItems), maxItems))
	for _, item := range profile.BrandItems {
		content := strings.TrimSpace(item.Content)
		if content == "" {
			continue
		}
		out = append(out, map[string]string{
			"topic":   truncateProjectText(strings.TrimSpace(item.Topic), 80),
			"content": truncateProjectText(content, 240),
		})
		if len(out) >= maxItems {
			break
		}
	}
	return out
}

func (s *Server) postDoneProjectBoardSnapshot(ctx context.Context, projectID, excludeTaskID string) []map[string]string {
	if s == nil || s.taskSvc == nil {
		return nil
	}
	filterProjectID := strings.TrimSpace(projectID)
	if filterProjectID == "default" {
		filterProjectID = ""
	}
	const maxItems = 16
	out := make([]map[string]string, 0, maxItems)
	for _, status := range []string{"blocked", "doing", "queued", "backlog"} {
		tasks, err := s.taskSvc.ListTasks(ctx, task.TaskFilter{ProjectID: filterProjectID, Status: status})
		if err != nil {
			continue
		}
		for _, t := range tasks {
			if t == nil || t.ID == "" || t.ID == excludeTaskID {
				continue
			}
			item := map[string]string{
				"id":       t.ID,
				"status":   t.Status,
				"priority": t.Priority,
				"title":    truncateProjectText(strings.TrimSpace(t.Title), 120),
			}
			if t.ProjectID != "" {
				item["project_id"] = t.ProjectID
			}
			out = append(out, item)
			if len(out) >= maxItems {
				return out
			}
		}
	}
	return out
}

func (s *Server) recentDoneTasksSnapshot(ctx context.Context, projectID, excludeTaskID string) []map[string]string {
	if s == nil || s.taskSvc == nil {
		return nil
	}
	filterProjectID := strings.TrimSpace(projectID)
	if filterProjectID == "default" {
		filterProjectID = ""
	}
	tasks, err := s.taskSvc.ListTasks(ctx, task.TaskFilter{ProjectID: filterProjectID, Status: task.TaskStatusDone})
	if err != nil || len(tasks) == 0 {
		return nil
	}
	sort.Slice(tasks, func(i, j int) bool {
		if tasks[i] == nil {
			return false
		}
		if tasks[j] == nil {
			return true
		}
		return tasks[i].UpdatedAt.After(tasks[j].UpdatedAt)
	})
	const maxItems = 12
	out := make([]map[string]string, 0, maxItems)
	for _, t := range tasks {
		if t == nil || t.ID == "" || t.ID == excludeTaskID {
			continue
		}
		item := map[string]string{
			"id":    t.ID,
			"title": truncateProjectText(strings.TrimSpace(t.Title), 120),
		}
		if t.ProjectID != "" {
			item["project_id"] = t.ProjectID
		}
		out = append(out, item)
		if len(out) >= maxItems {
			break
		}
	}
	return out
}

func (s *Server) hasActiveSiblingTask(ctx context.Context, roomID, excludeTaskID string) bool {
	if s == nil || s.taskSvc == nil || s.taskSvc.Store() == nil || strings.TrimSpace(roomID) == "" {
		return false
	}
	tasks, err := s.taskSvc.Store().ListTasks(ctx, task.TaskFilter{SourceRoomID: roomID})
	if err != nil {
		return false
	}
	for _, item := range tasks {
		if item == nil || item.ID == excludeTaskID {
			continue
		}
		if item.Status == task.TaskStatusQueued || item.Status == task.TaskStatusDoing || item.Status == task.TaskStatusReview {
			return true
		}
	}
	return false
}

func (s *Server) finalizeInboxPostDoneOutput(ctx context.Context, q db.InboxRequest, d *task.TaskDetailResponse, output string) string {
	if d == nil {
		return ""
	}
	// A completed worker report can already contain the requested approval
	// proposal. Preserve that canonical, reviewed payload even if the post-done
	// coordinator chooses a generic close-out reply or omits an action.
	if parseInboxApprovalPlan(d.Summary) != nil {
		imageIDs := s.taskDeliveredImageAttachmentIDs(ctx, &d.Task, d)
		output = formatTaskCompletionForInbox(d, len(imageIDs) > 0)
	}
	isCustomer := s.isCustomerRoom(ctx, q.RoomID)
	if !isCustomer && strings.Contains(output, "```cuan-customer-reply") {
		output, _ = splitCustomerReplyDraft(output)
	}
	if isCustomer && strings.Contains(output, "```cuan-customer-reply") {
		cleanBody, draft := splitCustomerReplyDraft(output)
		if !validCustomerReplyDraft(draft) {
			output = cleanBody
		}
	}
	if continued, ok := s.maybeAutoContinueAfterDone(ctx, q, d, output); ok {
		return continued
	}
	if strings.Contains(output, "```cuan-approval") && s.hasExistingFollowupProposal(ctx, q.RoomID, d) {
		cleanBody, _ := splitInboxApproval("agent", output)
		output = cleanBody
	}
	output = strings.TrimSpace(output)
	if output == "" {
		return ""
	}
	taskLink := taskWebPath(d.ProjectID, d.ID)
	if !strings.Contains(output, taskLink) {
		output += fmt.Sprintf("\n\n[Lihat rincian pekerjaan](%s)", taskLink)
	}
	output = deduplicateWorkLinks(output)
	if s.hasActiveSiblingTask(ctx, q.RoomID, d.ID) {
		if strings.Contains(output, "```cuan-prompt") {
			cleanBody, _ := splitInboxPromptChoices("agent", output)
			output = cleanBody
		}
	} else if !isCustomer && !strings.Contains(output, "```cuan-approval") {
		lang := "id"
		if assessment, ok := reviewAssessment(d, ""); ok && strings.TrimSpace(assessment.ResponseLanguage) != "" {
			lang = assessment.ResponseLanguage
		}
		if strings.Contains(output, "```cuan-prompt") {
			if cleanBody, parsed := splitInboxPromptChoices("agent", output); parsed != nil && !parsed.AllowOther && parsed.Input == nil {
				output = cleanBody + s.formatTaskNextOptionsFence(ctx, d.ProjectID, d.ID, parsed.Options, lang)
			}
		} else if assessment, found := latestPostReleaseNextOptionsAssessment(d); found {
			output += s.formatTaskNextOptionsFence(ctx, d.ProjectID, d.ID, assessment.NextOptions, assessment.ResponseLanguage)
		} else {
			output += s.formatTaskNextOptionsFence(ctx, d.ProjectID, d.ID, nil, lang)
		}
	}
	imageIDs := s.taskDeliveredImageAttachmentIDs(ctx, &d.Task, d)
	if len(imageIDs) > 0 {
		output = encodeAttachmentMessage(output, imageIDs)
	}
	return output
}

func (s *Server) fallbackPostDoneCompletionMessage(ctx context.Context, q db.InboxRequest) {
	if s == nil || s.projectStudioRepo == nil || s.taskSvc == nil {
		return
	}
	m, err := s.projectStudioRepo.GetMessageByID(ctx, q.MessageID)
	if err != nil || m == nil || m.RoomID != q.RoomID || !isInboxPostDoneMessage(m) {
		return
	}
	taskID := inboxPostDoneTaskID(m.Content)
	if taskID == "" {
		return
	}
	d, err := s.taskSvc.GetTaskDetail(ctx, taskID)
	if err != nil || d == nil || d.Status != task.TaskStatusDone || d.SourceRoomID == "" {
		return
	}
	if s.hasTaskCompletionBubble(ctx, d.SourceRoomID, d.ID) {
		return
	}
	fallbackCtx := context.WithValue(ctx, postDoneFallbackKey{}, true)
	if err := s.PostTaskCompletionMessage(fallbackCtx, &d.Task); err != nil {
		log.Printf("[post_done] fallback completion message failed task=%s room=%s: %v", d.ID, d.SourceRoomID, err)
	}
}

func (s *Server) buildPostDoneSystemPrompt(name, prompt string) string {
	return cuanPrompt.ConversationStyle + "\n\nYour display name: " + name + "\n\nResponse schema:\n" + inboxPostDoneSchema + "\n\n" + inboxPostDoneInstruction + "\n\nContext data:\n" + prompt
}

func (s *Server) isConfirmedCustomerRoom(ctx context.Context, roomID string) bool {
	if s == nil || roomID == "" {
		return false
	}
	if sess, err := s.crmSession(ctx, roomID); err == nil && sess != nil {
		return true
	}
	if s.projectStudioRepo == nil {
		return false
	}
	rm, err := s.projectStudioRepo.GetRoomByID(ctx, roomID)
	if err != nil || rm == nil {
		return false
	}
	if rm.Topic != "" && !strings.HasPrefix(rm.Topic, "agent:") && !strings.HasPrefix(rm.Topic, "agent-topic:") && rm.ID != defaultScrumMasterRoomID && rm.ID != defaultAntigravityRoomID {
		return true
	}
	if msgs, err := s.projectStudioRepo.ListMessagesByRoomID(ctx, roomID); err == nil {
		for _, m := range msgs {
			if m.AuthorType == "user" && (strings.HasPrefix(m.AuthorName, "Visitor") || (m.AuthorID != "" && m.AuthorID != "operator_user" && m.AuthorName != "Owner" && m.AuthorName != "You")) {
				return true
			}
		}
	}
	return false
}

func (s *Server) customerTaskSavedDraft(detail *task.TaskDetailResponse) string {
	if detail == nil {
		return ""
	}
	if d := extractCustomerReplyDraft(detail.CompleteNote); d != "" {
		return d
	}
	if d := extractCustomerReplyDraft(detail.Summary); d != "" {
		return d
	}
	if saved, ok := reviewAssessment(detail, ""); ok {
		if clean := strings.TrimSpace(saved.CustomerReplyDraft); validCustomerReplyDraft(clean) {
			return clean
		}
	}
	return ""
}
