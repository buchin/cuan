package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"regexp"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/executionpolicy"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

// autoResolveCompletedConversations periodically scans conversations whose work has finished (all tasks completed/canceled)
// and autonomously archives them after a tranquil 24-hour grace period of inactivity without human intervention.
func (s *Server) autoResolveCompletedConversations(ctx context.Context) {
	if s.taskSvc == nil || s.projectStudioRepo == nil || !s.executesInbox() {
		return
	}

	rooms, err := s.projectStudioRepo.ListAllRooms(ctx)
	if err != nil || len(rooms) == 0 {
		return
	}

	cutoff := time.Now().UTC().Add(-24 * time.Hour)

	var allRecentMessages map[string][]db.ProjectMessage
	if s.projectStudioRepo != nil {
		allRecentMessages, _ = s.projectStudioRepo.ListRecentMessages(ctx, 1)
	}

	preferences := itemPreferences{}
	if s.authSvc != nil {
		if ownerID, err := s.authSvc.OwnerID(ctx); err == nil && ownerID != "" {
			itemPreferencesMu.Lock()
			saved, _ := readItemPreferences(ownerID)
			itemPreferencesMu.Unlock()
			preferences = saved
		}
	}

	for _, room := range rooms {
		msgs := allRecentMessages[room.ID]
		if len(msgs) == 0 {
			continue
		}

		latestMsg := msgs[len(msgs)-1]
		if room.IsResolved(latestMsg.CreatedAt) {
			continue
		}

		// An owner or customer message that has not been answered must never
		// be auto-resolved, whether or not the room has tasks: resolving it
		// would hide the message that still needs a reply. This check used to
		// exist only on the task-free path, so a room with old tasks could be
		// closed while its last message was an unanswered customer question.
		if latestMsg.AuthorType != "agent" && latestMsg.AuthorType != "system" {
			continue
		}

		// Ensure there are no active, running, queued, or blocked tasks/launches/requests
		blocker, err := s.conversationResolutionBlocker(ctx, room.ID)
		if err != nil {
			continue
		}
		if blocker != "" {
			// A task that ended without success (blocked, failed) is not
			// executing and cannot finish by itself. Once the whole
			// conversation has been quiet past the grace period it must still
			// be able to leave the Inbox, otherwise the room is pinned there
			// forever. Only genuinely live work may keep it open.
			live, liveErr := s.conversationHasLiveWork(ctx, room.ID)
			if liveErr != nil || live {
				continue
			}
		}

		// Check if there are tasks for this room
		tasks, _ := s.taskSvc.Store().ListTasks(ctx, task.TaskFilter{SourceRoomID: room.ID})
		hasTasks := len(tasks) > 0
		if !hasTasks {
			legacy, _ := s.projectStudioRepo.ListTasksByRoomID(ctx, room.ID)
			hasTasks = len(legacy) > 0
		}

		if hasTasks {
			// All tasks must have completed > 24 hours ago
			allTasksOld := true
			for _, t := range tasks {
				if t.UpdatedAt.After(cutoff) {
					allTasksOld = false
					break
				}
			}
			if !allTasksOld {
				continue
			}
			// Do not auto-resolve if a recent message or unapproved proposal is waiting.
			if latestMsg.CreatedAt.After(cutoff) || strings.Contains(latestMsg.Content, "```cuan-approval") {
				continue
			}
		} else {
			// Fast path for non-task chats: check 24h cutoff
			if latestMsg.CreatedAt.After(cutoff) {
				continue
			}
			// Normal chat without tasks:
			// Unanswered customer messages must NEVER be auto-resolved
			if latestMsg.AuthorType != "agent" && latestMsg.AuthorType != "system" {
				continue
			}
		}

		// Enforce read-aware grace period: if the latest message was sent by an agent/system,
		// the grace countdown must only begin AFTER the operator has actually read it.
		// If unread, it must remain in the Inbox so the operator never misses the completed result.
		if latestMsg.AuthorType == "agent" || latestMsg.AuthorType == "system" {
			var readAt *time.Time

			if isSystemLifecycleNotice(latestMsg) {
				copied := latestMsg.CreatedAt
				readAt = &copied
			}

			// 1. Check message receipts for confirmed read
			if readAt == nil {
				if receiptRepo, ok := s.projectStudioRepo.(db.ChatReceiptRepository); ok {
					if receipts, err := receiptRepo.MessageReceipts(ctx, room.ID); err == nil {
						if r, exists := receipts[latestMsg.ID]; exists && r.ReadConfirmedAt != nil {
							copied := *r.ReadConfirmedAt
							readAt = &copied
						}
					}
				}
			}

			// 2. Check operator conversation item preferences
			state := preferences["conversation:"+room.ID]
			if state.Unread {
				// Operator explicitly marked conversation as unread; do not auto-resolve
				continue
			}
			if state.ReadAt != "" {
				if prefCutoff, err := time.Parse(time.RFC3339Nano, state.ReadAt); err == nil {
					if !latestMsg.CreatedAt.After(prefCutoff) {
						if readAt == nil || prefCutoff.After(*readAt) {
							readAt = &prefCutoff
						}
					}
				}
			}

			// If the completion message has never been read, keep it in Inbox!
			if readAt == nil {
				// If customer live chat and answered by system/agent > 24h ago with no visitor replies:
				if !hasTasks && latestMsg.CreatedAt.Before(cutoff) {
					readAt = &latestMsg.CreatedAt
				} else {
					continue
				}
			}

			// 24-hour grace period must elapse AFTER the message was read
			if readAt.After(cutoff) {
				continue
			}
		}

		now := time.Now().UTC()
		if err := s.projectStudioRepo.SetRoomResolved(ctx, room.ID, &now); err != nil {
			log.Printf("[Watchdog] Auto-resolve conversation %s failed: %v", room.ID, err)
			continue
		}

		s.publishInbox(room.ID)
		s.requestStorageMaintenance()
		log.Printf("[Watchdog] Proactively auto-resolved completed conversation %s after 24h grace period", room.ID)
	}
}

var (
	prePublicationGapRe = regexp.MustCompile(`(?im)\s*Remaining gap:\s*[^\n]*(?:not yet pushed|not yet merged|not yet deployed|belum di-push|belum di-merge|belum dirilis)[^\n]*\.?`)
	unconfirmedDeployRe = regexp.MustCompile(`(?im)\s*Verifikasi deployment production belum dikonfirmasi\.?`)
	multiNewlineRe      = regexp.MustCompile(`\n{3,}`)
)

// sanitizePostPublicationCompleteNote removes stale pre-publication gap notes
// once a task has been merged, pushed, and verified live.
func sanitizePostPublicationCompleteNote(note string) string {
	cleaned := prePublicationGapRe.ReplaceAllString(note, "")
	cleaned = unconfirmedDeployRe.ReplaceAllString(cleaned, "")
	cleaned = multiNewlineRe.ReplaceAllString(cleaned, "\n\n")
	return strings.TrimSpace(cleaned)
}

func extractNativeReleaseHandoffCommit(activities []*task.TaskActivity) string {
	for _, a := range activities {
		if a != nil && a.ActivityType == "native_release_handoff" {
			var p struct {
				SourceCommit string `json:"source_commit"`
			}
			if json.Unmarshal([]byte(a.Message), &p) == nil && releaseObjectID.MatchString(p.SourceCommit) {
				return p.SourceCommit
			}
		}
	}
	return ""
}

// codeTaskRequiresVerifiedPublication reports whether a task needs a verified,
// live-contained commit before the watchdog may mark it done. That is the case
// for a code task on a project with auto-deploy (or a repo-backed code project)
// unless the task explicitly forbids deploying or was declared read-only. It is
// evaluated from the task's policy and project settings alone - not from the
// presence of a well-formed CommitSHA - so a task whose commit metadata is
// missing, empty or malformed is still held in review instead of being completed
// with a fabricated "verified live" note.
func (s *Server) codeTaskRequiresVerifiedPublication(ctx context.Context, detail *task.TaskDetailResponse) bool {
	if detail == nil || s.projectSvc == nil || detail.ProjectID == "" {
		return false
	}
	if detail.ExecutionCategory != "" && detail.ExecutionCategory != task.ExecutionCategoryCode {
		return false
	}
	basePolicy := executionpolicy.FromInstructions(detail.Instructions)
	if basePolicy.DenyDeploy || basePolicy.ReadOnlyRepository {
		return false
	}
	proj, err := s.projectSvc.Get(ctx, detail.ProjectID)
	if err != nil || proj == nil {
		return false
	}
	if project.SettingsFromMetadata(proj.Metadata).IsAutoDeployEnabled() {
		return true
	}
	return strings.TrimSpace(proj.RepoURL) != ""
}

// hasActiveInboxWorkReview reports whether an Inbox work review for this task
// is currently queued, running, or being claimed in-process, so the watchdog
// does not race with an active coordinator review by marking the task done
// underneath it.
func (s *Server) hasActiveInboxWorkReview(ctx context.Context, detail *task.TaskDetailResponse) bool {
	if s == nil || detail == nil || detail.ID == "" {
		return false
	}
	if detail.LatestAttempt != nil && detail.LatestAttempt.ID != "" {
		if _, busy := s.inboxWorkers.Load("review-queue:" + detail.LatestAttempt.ID); busy {
			return true
		}
	}
	if detail.SourceRoomID == "" || s.projectStudioRepo == nil {
		return false
	}
	reqRepo, ok := s.projectStudioRepo.(db.InboxRequestRepository)
	if !ok {
		return false
	}
	requests, err := reqRepo.ListInboxRequests(ctx, detail.SourceRoomID)
	if err != nil {
		return false
	}
	taskMarker := "/tasks/" + detail.ID
	for _, q := range requests {
		if q.State != "queued" && q.State != "running" && q.State != "cancelling" {
			continue
		}
		msg, err := s.projectStudioRepo.GetMessageByID(ctx, q.MessageID)
		if err != nil || msg == nil {
			continue
		}
		if msg.AuthorType == "system" && msg.AuthorID == "cuan_work_review" && strings.Contains(msg.Content, taskMarker) {
			return true
		}
	}
	return false
}

// reconcileTaskToDone approves a reconciled task without leaving it stranded.
//
// The task service only allows approval from review, so a reconciler that has
// completion evidence promotes the task to review first. When the service
// refuses the approval (no successful result, missing note, incomplete
// criteria) every previous caller discarded the error and left the task in
// review. Nothing was evaluating it, so the next cycle promoted it again and the
// task flipped blocked <-> review every five minutes (production
// msg_c848687d), guaranteeing neither state could ever resolve. Restore the
// honest previous state and record the refusal instead.
const reconcileBlockedRetryBackoff = 5 * time.Minute

func recentlyRestoredToBlocked(detail *task.TaskDetailResponse, now time.Time) bool {
	if detail == nil || detail.Status != task.TaskStatusBlocked {
		return false
	}
	cutoff := now.Add(-reconcileBlockedRetryBackoff)
	var latestBlockAt time.Time
	for _, a := range detail.Activities {
		if a == nil || a.ActivityType != "status_change" {
			continue
		}
		if a.OldStatus == task.TaskStatusReview && a.NewStatus == task.TaskStatusBlocked && a.CreatedAt.After(latestBlockAt) {
			latestBlockAt = a.CreatedAt
		}
	}
	if latestBlockAt.IsZero() || latestBlockAt.Before(cutoff) {
		return false
	}
	// A newer attempt finished OR a fresh healthy deployment receipt arrived
	// after the bounce back to blocked means new evidence arrived, so allow
	// immediate reconciliation (production: msg_fae19236 deployed 64s after block).
	if detail.LatestAttempt != nil {
		attemptAt := detail.LatestAttempt.CreatedAt
		if detail.LatestAttempt.FinishedAt != nil {
			attemptAt = *detail.LatestAttempt.FinishedAt
		}
		if attemptAt.After(latestBlockAt) {
			return false
		}
	}
	if _, verifiedAt, ok := latestHealthyDeploymentReceipt(detail); ok && verifiedAt.After(latestBlockAt) {
		return false
	}
	return true
}

func (s *Server) reconcileTaskToDone(ctx context.Context, detail *task.TaskDetailResponse, req task.UpdateTaskRequest, reason string) (*task.Task, bool) {
	if detail == nil || s.taskSvc == nil {
		return nil, false
	}
	if recentlyRestoredToBlocked(detail, time.Now()) {
		return nil, false
	}
	original := detail.Status
	if detail.Status != task.TaskStatusReview {
		reviewStatus := task.TaskStatusReview
		if _, err := s.taskSvc.UpdateTask(ctx, detail.ID, "scrum_master", task.UpdateTaskRequest{
			Status:       &reviewStatus,
			DoDChecklist: req.DoDChecklist,
		}); err != nil {
			log.Printf("[Watchdog AI Orchestrator] Could not promote task %s for completion: %v", detail.ID, err)
			return nil, false
		}
		detail.Status = task.TaskStatusReview
	}
	doneStatus := task.TaskStatusDone
	req.Status = &doneStatus
	updated, err := s.taskSvc.UpdateTask(ctx, detail.ID, "scrum_master", req)
	if err == nil && updated != nil {
		log.Printf("[Watchdog AI Orchestrator] Autonomously reconciled task %s -> DONE (%s)", detail.ID, reason)
		detail.Task = *updated
		return updated, true
	}
	if err != nil {
		log.Printf("[Watchdog AI Orchestrator] Reconciler could not complete task %s: %v", detail.ID, err)
	} else {
		log.Printf("[Watchdog AI Orchestrator] Reconciler could not complete task %s: no task was returned", detail.ID)
	}
	if original != task.TaskStatusReview {
		restore := original
		if _, restoreErr := s.taskSvc.UpdateTask(ctx, detail.ID, "scrum_master", task.UpdateTaskRequest{Status: &restore}); restoreErr != nil {
			log.Printf("[Watchdog AI Orchestrator] Could not restore task %s to %s: %v", detail.ID, restore, restoreErr)
		} else {
			detail.Status = restore
		}
	}
	return nil, false
}

// reconcileVerifiedPublicationTasks scans tasks in status 'review' or 'blocked'
// and checks if their applied or result commit is already verified and contained
// in the running live release. If so, it autonomously transitions the task to 'done',
// marks all DoD items completed, and posts the completion delivery report to the chat room.
func (s *Server) taskPublicationVerifiedLive(ctx context.Context, detail *task.TaskDetailResponse) (string, bool) {
	if s == nil || detail == nil {
		return "", false
	}
	if obs := s.inboxReviewPublication(ctx, detail); obs != nil && obs.Verified && obs.Provenance != "verified_current_project_snapshot" && (obs.ResultCommitContained == nil || *obs.ResultCommitContained) {
		return obs.Commit, true
	}
	if detail.ProjectID == "" {
		return "", false
	}
	handoffCommit := extractNativeReleaseHandoffCommit(detail.Activities)
	candidates := []string{detail.CommitSHA, extractAppliedCommitSHA(detail.CompleteNote), handoffCommit}
	if s.projectSvc != nil {
		if running := s.runningProjectRelease(ctx, detail); running != nil && running.Commit != "" {
			for _, cand := range candidates {
				if cand == "" || !releaseObjectID.MatchString(cand) {
					continue
				}
				if cand == running.Commit {
					return cand, true
				}
				if contained, err := s.projectSvc.PublishedCommitContained(ctx, detail.ProjectID, cand, running.Commit); err == nil && contained {
					return cand, true
				}
			}
		}
	}
	if s.projectDeploymentRepo != nil {
		for _, cand := range candidates {
			if cand == "" || !releaseObjectID.MatchString(cand) {
				continue
			}
			if dep, err := s.findSucceededDeploymentForCommit(ctx, detail.ProjectID, cand, ""); err == nil && dep != nil {
				return cand, true
			}
		}
	}
	return "", false
}

// latestUnfinishedReviewSatisfiedByLiveRelease reports whether a stale
// non-pass review verdict only complained about pending publication and the
// task's exact/applied commit is now verified live with no failed code attempt.
// Once merged and deployed live, the task must close deterministically to done
// without spinning another AI review round (production: msg_fae19236 / PR #55).
func (s *Server) latestUnfinishedReviewSatisfiedByLiveRelease(ctx context.Context, detail *task.TaskDetailResponse) bool {
	if detail == nil || detail.ExecutionCategory != "" && detail.ExecutionCategory != task.ExecutionCategoryCode {
		return false
	}
	if !latestAttemptAllowsAutoApply(detail) {
		return false
	}
	latest, ok := reviewAssessment(detail, "")
	if !ok || latest.SourceReview == "revise" || latest.RequestedOutcome == "needs_input" {
		return false
	}
	unneededVerifierGate := strings.TrimSpace(latest.Finding) == "Hasil kode belum diperiksa dalam sesi verifikasi terpisah." &&
		!task.RequiresVerify(detail.RequiredStages) && hasPassedChecksForLiveRelease(detail)
	if !pendingPublicationFromAssessment(latest) && !unneededVerifierGate {
		return false
	}
	if s.visualAcceptancePending(ctx, detail) {
		return false
	}
	_, live := s.taskPublicationVerifiedLive(ctx, detail)
	return live
}

func (s *Server) reconcileVerifiedPublicationTasks(ctx context.Context) {
	if s.taskSvc == nil || s.projectStudioRepo == nil {
		return
	}
	s.reopenWatchdogClosedInboxTasks(ctx)

	reviewTasks, _ := s.watchdogTaskStatusReferences(ctx, task.TaskStatusReview)
	blockedTasks, _ := s.watchdogTaskStatusReferences(ctx, task.TaskStatusBlocked)

	var candidates []task.TaskStatusReference
	candidates = append(candidates, reviewTasks...)
	candidates = append(candidates, blockedTasks...)

	for _, item := range candidates {
		if item.ID == "" {
			continue
		}
		detail, err := s.taskSvc.GetTaskDetail(ctx, item.ID)
		if err != nil || detail == nil || detail.Status == task.TaskStatusDone || detail.Status == "cancelled" || detail.Status == "canceled" {
			continue
		}
		// A current coordinator verdict is authoritative for every task type,
		// EXCEPT when its only gap was pending publication and that exact/applied
		// commit is now verified live on production.
		if _, unfinished := currentUnfinishedInboxReview(detail); unfinished && !s.latestUnfinishedReviewSatisfiedByLiveRelease(ctx, detail) {
			continue
		}
		// A reconciler must only complete work the service can approve. Golden
		// evidence on a task whose attempts all failed cannot be approved, and
		// promoting it to review anyway stranded it there every cycle.
		if !detail.Approvable() {
			continue
		}
		// Delivered screenshots are acceptance evidence the review still has to
		// read. Closing the task first only lets reconcileVisualAcceptances
		// reopen the exact same task, so both sides flip it forever and each
		// cycle holds the project's code lane. The visual gate owns this decision
		// until the images have actually been inspected.
		if s.visualAcceptancePending(ctx, detail) {
			continue
		}
		// Never let the watchdog race ahead of an active or queued coordinator
		// work review; let cuan_work_review finish judging the task and emit its
		// unified room response instead of stealing it mid-flight.
		if s.hasActiveInboxWorkReview(ctx, detail) {
			continue
		}

		// 1. Code tasks: Check if result commit, applied commit, or handoff commit is verified in live release
		if detail.ExecutionCategory == "" || detail.ExecutionCategory == task.ExecutionCategoryCode {
			// Never autonomously mark a code task done while its latest attempt
			// failed or its latest review assessment explicitly asked for
			// non-publication revision (e.g. failed live-inspection project checks).
			// Exceptions: a native release lane bookkeeping loss, OR a read-only
			// observer after a succeeded implementation attempt whose commit is
			// now verified live.
			if detail.LatestAttempt != nil && detail.LatestAttempt.Status == task.AttemptStatusFailed && !nativeReleaseLaneFailure(detail.LatestAttempt) && !latestAttemptAllowsAutoApply(detail) {
				continue
			}
			if latest, ok := reviewAssessment(detail, ""); ok && (latest.Decision == "revise" || latest.Decision == "blocked") && latest.RemainingWork != "" && latest.RemainingWork != "publication" && !s.latestUnfinishedReviewSatisfiedByLiveRelease(ctx, detail) {
				continue
			}
			obs := s.inboxReviewPublication(ctx, detail)
			// A code task on a publish-capable auto-deploy project is only "done"
			// when a real commit is verified in the live release. Compute this
			// independently of CommitSHA: an empty or malformed SHA is precisely
			// the case where the DoD-only branch below used to fabricate a
			// "diverifikasi aktif pada rilis live (verified)" note and mark the
			// task done without any evidence the change shipped.
			autoDeployCodePending := s.codeTaskRequiresVerifiedPublication(ctx, detail)
			isVerified := false
			actuallyPublishedInLive := false
			verifiedCommit := ""

			if liveCommit, live := s.taskPublicationVerifiedLive(ctx, detail); live {
				isVerified = true
				actuallyPublishedInLive = true
				verifiedCommit = liveCommit
			}

			// Autonomous reconciliation for tasks whose verification is confirmed or whose DoD is 100% satisfied.
			// A task parked in 'blocked' after its work actually succeeded (the runner
			// finished but publication/verification bookkeeping stalled) must converge
			// too, or it sits in the queue forever behind the one code lane. The
			// latestFailed/publication guards below still apply. Publication pending
			// is decided by codeTaskRequiresVerifiedPublication, never by prose in
			// the completion note: that text marker only exists after a merge, so
			// treating its presence as the gate stranded honest work when the note
			// was cleaned or written by another path.
			latestFailed := detail.LatestAttempt != nil && detail.LatestAttempt.Status == task.AttemptStatusFailed
			reconcilableStatus := detail.Status == task.TaskStatusReview || detail.Status == task.TaskStatusBlocked
			if !isVerified && !latestFailed && !autoDeployCodePending && reconcilableStatus && (obs == nil || !obs.Required) {
				// A task may carry no DoD checklist at all (42 done tasks do). For
				// those, "every item complete" is vacuously true only when the task
				// actually delivered a report — otherwise the gate can never pass
				// and the task is stranded in review/blocked forever (production: a
				// Daily Ship Log drafting task with 0 DoD items and a complete
				// summary sat blocked for days).
				allDoDMet := true
				for _, item := range detail.DoDChecklist {
					if !item.Completed {
						allDoDMet = false
						break
					}
				}
				hasReport := strings.TrimSpace(detail.Summary) != "" && strings.TrimSpace(detail.CompleteNote) != ""
				delivered := allDoDMet && (len(detail.DoDChecklist) > 0 || hasReport)

				if delivered {
					if detail.CommitSHA != "" {
						isVerified = true
						verifiedCommit = detail.CommitSHA
					} else if applied := extractAppliedCommitSHA(detail.CompleteNote); applied != "" && releaseObjectID.MatchString(applied) {
						isVerified = true
						verifiedCommit = applied
					} else if running := s.runningProjectRelease(ctx, detail); running != nil && running.Commit != "" {
						isVerified = true
						verifiedCommit = running.Commit
					}
					// No real commit anywhere means there is no live publication
					// evidence. Leave isVerified false so the task stays in review
					// instead of being completed with the fabricated "verified" token.
				}
			}

			if isVerified {
				completedDoD := make([]task.DoDItem, len(detail.DoDChecklist))
				for i, itm := range detail.DoDChecklist {
					completedDoD[i] = task.DoDItem{
						ID:        itm.ID,
						Text:      itm.Text,
						Evidence:  itm.Evidence,
						Completed: true,
					}
				}
				note := sanitizePostPublicationCompleteNote(detail.CompleteNote)
				// A task that published nothing (read-only/ops, no commit) is
				// finished by its report, not by a release. Never claim a live
				// deployment for it — the old marker printed an empty SHA
				// ("...rilis live ().").
				publishedCommit := actuallyPublishedInLive && releaseObjectID.MatchString(verifiedCommit)
				if publishedCommit {
					displayCommit := verifiedCommit
					if len(displayCommit) > 8 {
						displayCommit = displayCommit[:8]
					}
					verifiedMarker := fmt.Sprintf("🚀 Perubahan telah diverifikasi aktif pada rilis live (%s).", displayCommit)
					if !strings.Contains(note, "telah diverifikasi aktif pada rilis live") && !strings.Contains(note, "Perubahan telah berhasil diterapkan") {
						if note != "" {
							note += "\n\n"
						}
						note += verifiedMarker
					}
				}
				summary := strings.TrimSpace(detail.Summary)
				if summary == "" {
					if publishedCommit {
						summary = fmt.Sprintf("Pekerjaan '%s' telah selesai dan diverifikasi aktif pada rilis produksi.", detail.Title)
					} else {
						summary = fmt.Sprintf("Pekerjaan '%s' telah selesai dengan seluruh kriteria terpenuhi.", detail.Title)
					}
				}

				updated, ok := s.reconcileTaskToDone(ctx, detail, task.UpdateTaskRequest{
					Summary:      &summary,
					CompleteNote: &note,
					DoDChecklist: &completedDoD,
				}, "verified commit "+verifiedCommit)
				if ok {
					if err := s.PostTaskCompletionMessage(ctx, updated); err != nil {
						log.Printf("[WatchdogReconcile] PostTaskCompletionMessage failed task=%s: %v", updated.ID, err)
					}
					s.DispatchTaskCompletedPush(ctx, updated)
					if detail.SourceRoomID != "" {
						s.publishInbox(detail.SourceRoomID)
					}
					continue
				}
			}
		}

		// 2. Audit / non-code / ops tasks: a read-only or ops task publishes
		// nothing, so its completion is its report. Converge it when every DoD
		// item is met and a report exists — not on brittle wording. The old
		// check required the note to literally contain "berhasil", "lulus" or
		// "100%", so a finished audit with a clean Indonesian report stayed
		// blocked forever (production: msg_28fd0469 met 5/5 DoD, never done).
		isNonPublishing := detail.ExecutionCategory == task.ExecutionCategoryOps ||
			detail.ExecutionCategory == task.ExecutionCategoryReadOnly
		// A task with no DoD checklist at all cannot be judged by "every item
		// complete"; 42 tasks already reached done that way. Treat an empty
		// checklist as satisfied and let the report requirement below decide.
		allDoDComplete := true
		for _, itm := range detail.DoDChecklist {
			if !itm.Completed {
				allDoDComplete = false
				break
			}
		}
		reportPresent := strings.TrimSpace(detail.Summary) != "" && strings.TrimSpace(detail.CompleteNote) != ""
		// A content-result task (no source delta, nothing to publish) is finished
		// by its report. Its title need not contain "audit"/"pemeliharaan": a
		// Daily Ship Log draft is exactly this shape and used to stay blocked.
		contentOnly := taskHasNoSourceDelta(detail)
		if (isNonPublishing || contentOnly) && reportPresent && allDoDComplete {
			completedDoD := make([]task.DoDItem, len(detail.DoDChecklist))
			for i, itm := range detail.DoDChecklist {
				completedDoD[i] = task.DoDItem{
					ID:        itm.ID,
					Text:      itm.Text,
					Evidence:  itm.Evidence,
					Completed: true,
				}
			}
			summary := strings.TrimSpace(detail.Summary)
			note := detail.CompleteNote
			updated, ok := s.reconcileTaskToDone(ctx, detail, task.UpdateTaskRequest{
				Summary:      &summary,
				CompleteNote: &note,
				DoDChecklist: &completedDoD,
			}, "completed audit report")
			if ok {
				if err := s.PostTaskCompletionMessage(ctx, updated); err != nil {
					log.Printf("[WatchdogReconcile] PostTaskCompletionMessage failed task=%s: %v", updated.ID, err)
				}
				s.DispatchTaskCompletedPush(ctx, updated)
				if detail.SourceRoomID != "" {
					s.publishInbox(detail.SourceRoomID)
				}
			}
		}
	}

	// 3. Reconcile done tasks to guarantee completion delivery notifications are published
	var doneTaskIDs []string
	if reader, ok := s.taskSvc.Store().(task.TaskStatusReader); ok {
		doneTaskIDs, _ = reader.RecentTaskIDsByStatus(ctx, task.TaskStatusDone, 25)
	} else if doneTasks, err := s.taskSvc.ListTasks(ctx, task.TaskFilter{Status: task.TaskStatusDone}); err == nil {
		if len(doneTasks) > 25 {
			doneTasks = doneTasks[:25]
		}
		for _, dItem := range doneTasks {
			if dItem != nil {
				doneTaskIDs = append(doneTaskIDs, dItem.ID)
			}
		}
	}
	for _, id := range doneTaskIDs {
		if id == "" {
			continue
		}
		detail, err := s.taskSvc.GetTaskDetail(ctx, id)
		if err != nil || detail == nil {
			continue
		}
		targetRoom := detail.SourceRoomID
		if targetRoom == "" && s.projectStudioRepo != nil {
			if recentMap, err := s.projectStudioRepo.ListRecentMessages(ctx, 20); err == nil {
				taskPattern := "/tasks/" + detail.ID
				var earliestTime time.Time
				for rID, msgs := range recentMap {
					for _, m := range msgs {
						if strings.Contains(m.Content, taskPattern) {
							if targetRoom == "" || m.CreatedAt.Before(earliestTime) {
								targetRoom = rID
								earliestTime = m.CreatedAt
							}
						}
					}
				}
			}
			if targetRoom != "" {
				detail.SourceRoomID = targetRoom
				if _, err := s.taskSvc.UpdateTask(ctx, detail.ID, "coordinator", task.UpdateTaskRequest{SourceRoomID: &targetRoom}); err != nil {
					log.Printf("[WatchdogReconcile] bind source_room_id failed task=%s room=%s: %v", detail.ID, targetRoom, err)
				}
			}
		}
		if targetRoom != "" {
			s.ensureTaskCompletionDelivered(ctx, detail, targetRoom)
		}
	}
}

