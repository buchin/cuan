package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/runner"
	"github.com/buchin/cuan/internal/server/deploycoord"
	"github.com/buchin/cuan/internal/task"
)

// InitScrumEngine initializes the autonomous event-driven Scrum Engine,
// binding completion listeners to runner events and deploy completion listeners.
func (s *Server) InitScrumEngine(ctx context.Context) {
	if s.deployCoordinator != nil {
		if s.cfg != nil && strings.TrimSpace(s.cfg.ProjectsDir) != "" {
			s.deployCoordinator.SetStateDir(filepath.Join(s.cfg.ProjectsDir, ".cuan-deploy-jobs"))
		}
		s.deployCoordinator.SetShouldSkip(func(bgCtx context.Context, job DeployJob) (bool, string) {
			existing, err := s.findSucceededDeploymentForCommit(bgCtx, job.ProjectID, job.CommitSHA, "")
			if err != nil || existing == nil {
				return false, ""
			}
			return true, "deployment " + existing.ID + " already succeeded for commit"
		})
		s.deployCoordinator.SetOnDeploySuccess(func(bgCtx context.Context, job DeployJob) {
			s.handleDeployCoordinatorSuccess(bgCtx, job)
			s.reconcileVerifiedPublicationTasks(bgCtx)
		})
		s.deployCoordinator.SetOnDeployFailure(func(bgCtx context.Context, job DeployJob, err error) {
			s.handleDeployCoordinatorFailure(bgCtx, job, err)
		})
		s.deployCoordinator.Recover(ctx)
	}
	s.reconcileOrphanedDeploymentsOnStartup(ctx)

	bus := runner.GlobalEventBus
	if s.runnerSvc != nil && s.runnerSvc.EventBus() != nil {
		bus = s.runnerSvc.EventBus()
	}
	if bus != nil {
		bus.SubscribeCompleted(func(evtCtx context.Context, evt runner.AttemptCompletedEvent) error {
			// The bus dispatches completed events in detached goroutines
			// (events.go Publish), so this callback can outlive the request that
			// produced it. A draining worker must not begin new Inbox work: the
			// same stop signal already gates the delivery scan, the launch
			// drain, the watchdog and every other background entry point. Without
			// it a late completion could start a review for a worker that is
			// already shutting down.
			if s.disableBackgroundInboxUpdates.Load() || s.inboxStopping.Load() {
				return nil
			}
			s.handleRunnerAttemptCompleted(evtCtx, evt)
			return nil
		})
	}
}

// onRunnerAttemptCompleted is called when cuan-runner reports an attempt finished via HTTP POST.
func (s *Server) onRunnerAttemptCompleted(ctx context.Context, att *task.TaskAttempt) {
	// Same contract as the event-bus subscriber above: this path also defers the
	// review into a detached goroutine, so it must not start Inbox work once the
	// worker is draining.
	if att == nil || att.TaskID == "" || s.disableBackgroundInboxUpdates.Load() || s.inboxStopping.Load() {
		return
	}
	s.requestStorageMaintenance()
	exitCode := 0
	if att.ExitCode != nil {
		exitCode = *att.ExitCode
	}
	bgCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 60*time.Second)
	go func() {
		defer cancel()
		s.handleRunnerAttemptCompleted(bgCtx, runner.AttemptCompletedEvent{
			TaskID:       att.TaskID,
			AttemptID:    att.ID,
			Status:       string(att.Status),
			ExitCode:     exitCode,
			ErrorMessage: att.ErrorMessage,
		})
	}()
}

func (s *Server) handleDeployCoordinatorSuccess(ctx context.Context, job DeployJob) {
	now := time.Now().UTC()
	if s.projectDeploymentRepo != nil && job.ProjectID != "" && releaseObjectID.MatchString(job.CommitSHA) {
		isCuan := false
		if s.projectSvc != nil {
			if proj, err := s.projectSvc.Get(ctx, job.ProjectID); err == nil {
				isCuan = isCuanProject(proj)
			}
		}
		depID := fmt.Sprintf("dep_%s", job.CommitSHA[:16])
		// A Cuan project's release lane owns the deployment row and emits when it
		// reconciles the active release; the deterministic ID makes both paths
		// share one event instead of notifying twice.
		recorded := isCuan
		if !isCuan {
			branch := job.Branch
			if branch == "" {
				branch = "main"
			}
			existing, _ := s.projectDeploymentRepo.GetByID(ctx, depID)
			if existing == nil {
				recorded = s.projectDeploymentRepo.Create(ctx, &db.ProjectDeployment{
					ID:          depID,
					ProjectID:   job.ProjectID,
					CommitSHA:   job.CommitSHA,
					ShortSHA:    job.CommitSHA[:7],
					Branch:      branch,
					Status:      db.DeploymentStatusSuccess,
					StartedAt:   job.EnqueuedAt,
					CompletedAt: &now,
					CreatedAt:   now,
					UpdatedAt:   now,
				}) == nil
			} else {
				existing.Status = db.DeploymentStatusSuccess
				existing.CompletedAt = &now
				existing.UpdatedAt = now
				recorded = s.projectDeploymentRepo.Update(ctx, existing) == nil
			}
		}
		if recorded {
			s.publishDeploymentExtensionEvent(ctx, job.ProjectID, depID, db.DeploymentStatusSuccess)
		}
	}

	if job.TaskID == "" || s.taskSvc == nil {
		return
	}
	detail, err := s.taskSvc.GetTaskDetail(ctx, job.TaskID)
	if err != nil || detail == nil || detail.Status == task.TaskStatusDone || detail.Status == "cancelled" || detail.Status == "canceled" {
		return
	}
	commitSHA := job.CommitSHA
	if !releaseObjectID.MatchString(commitSHA) {
		commitSHA = detail.CommitSHA
	}
	if detail.LatestAttempt != nil && releaseObjectID.MatchString(commitSHA) && !task.VerifiedDeployment(detail.Activities, detail.LatestAttempt, commitSHA, now) {
		receipt := task.DeploymentReceipt{
			Version:     1,
			TaskID:      detail.ID,
			AttemptID:   detail.LatestAttempt.ID,
			CommitSHA:   commitSHA,
			ReleaseSHA:  commitSHA,
			Environment: "production",
			Health:      "healthy",
		}
		raw, _ := json.Marshal(receipt)
		if err := s.taskSvc.Store().CreateActivity(ctx, &task.TaskActivity{
			ID:           task.DeploymentReceiptID(detail.ID, detail.LatestAttempt.ID, commitSHA),
			TaskID:       detail.ID,
			AttemptID:    &detail.LatestAttempt.ID,
			ActivityType: "deployment_verified",
			Author:       "cuan-deploy",
			Message:      string(raw),
			CreatedAt:    now,
		}); err != nil {
			log.Printf("[scrum-engine] task=%s commit=%s record deployment_verified failed: %v", detail.ID, commitSHA, err)
		}
	}

	completedDoD := make([]task.DoDItem, len(detail.DoDChecklist))
	for i, itm := range detail.DoDChecklist {
		completedDoD[i] = task.DoDItem{
			ID:        itm.ID,
			Text:      itm.Text,
			Evidence:  itm.Evidence,
			Completed: true,
		}
	}
	note := strings.ReplaceAll(detail.CompleteNote, " Verifikasi deployment production belum dikonfirmasi.", "")
	note = strings.TrimSpace(note)
	shortSHA := commitSHA
	if len(shortSHA) > 8 {
		shortSHA = shortSHA[:8]
	}
	if shortSHA == "" {
		shortSHA = "live"
	}
	verifiedMarker := fmt.Sprintf("🚀 Perubahan telah diverifikasi aktif pada rilis live (%s).", shortSHA)
	if !strings.Contains(note, "telah diverifikasi aktif pada rilis live") {
		if note != "" {
			note += "\n\n"
		}
		note += verifiedMarker
	}
	doneStatus := task.TaskStatusDone
	summary := strings.TrimSpace(detail.Summary)
	if summary == "" {
		summary = fmt.Sprintf("Pekerjaan '%s' telah selesai dan di-deploy ke production.", detail.Title)
	}
	updated, err := s.taskSvc.UpdateTask(ctx, detail.ID, "system", task.UpdateTaskRequest{
		Status:       &doneStatus,
		Summary:      &summary,
		CompleteNote: &note,
		DoDChecklist: &completedDoD,
	})
	if err == nil && updated != nil {
		log.Printf("[DeployCoordinator] Completed task %s -> DONE after deploy_script succeeded (commit %s)", detail.ID, shortSHA)
		if postErr := s.PostTaskCompletionMessage(ctx, updated); postErr != nil {
			log.Printf("[DeployCoordinator] PostTaskCompletionMessage failed for task %s room=%s: %v", updated.ID, updated.SourceRoomID, postErr)
		}
		s.DispatchTaskCompletedPush(ctx, updated)
		if detail.SourceRoomID != "" {
			s.publishInbox(detail.SourceRoomID)
		}
	}
}

func (s *Server) handleDeployCoordinatorFailure(ctx context.Context, job DeployJob, deployErr error) {
	now := time.Now().UTC()
	if s.projectDeploymentRepo != nil && job.ProjectID != "" && releaseObjectID.MatchString(job.CommitSHA) {
		branch := job.Branch
		if branch == "" {
			branch = "main"
		}
		depID := fmt.Sprintf("dep_%s", job.CommitSHA[:16])
		existing, _ := s.projectDeploymentRepo.GetByID(ctx, depID)
		recorded := false
		errMsg := ""
		if deployErr != nil {
			errMsg = strings.TrimSpace(deployErr.Error())
			if len(errMsg) > 2000 {
				errMsg = errMsg[:2000] + "..."
			}
		}
		if existing == nil {
			recorded = s.projectDeploymentRepo.Create(ctx, &db.ProjectDeployment{
				ID:           depID,
				ProjectID:    job.ProjectID,
				CommitSHA:    job.CommitSHA,
				ShortSHA:     job.CommitSHA[:7],
				Branch:       branch,
				Status:       db.DeploymentStatusFailed,
				ErrorMessage: errMsg,
				StartedAt:    job.EnqueuedAt,
				CompletedAt:  &now,
				CreatedAt:    now,
				UpdatedAt:    now,
			}) == nil
		} else {
			existing.Status = db.DeploymentStatusFailed
			existing.ErrorMessage = errMsg
			existing.CompletedAt = &now
			existing.UpdatedAt = now
			recorded = s.projectDeploymentRepo.Update(ctx, existing) == nil
		}
		if recorded {
			s.publishDeploymentExtensionEvent(ctx, job.ProjectID, depID, db.DeploymentStatusFailed)
		}
	}
	if job.TaskID == "" || s.taskSvc == nil || deployErr == nil {
		return
	}
	detail, err := s.taskSvc.GetTaskDetail(ctx, job.TaskID)
	if err != nil || detail == nil || detail.Status == task.TaskStatusDone {
		return
	}
	note := strings.TrimSpace(detail.CompleteNote)
	if !strings.Contains(note, deployProductionFailMarker) {
		if note != "" {
			note += "\n\n"
		}
		note += fmt.Sprintf("%s: %v", deployProductionFailMarker, deployErr)
	}
	autoRepair := shouldAutoRepairDeployDependencyFailure(detail, deployErr)
	if autoRepair {
		note += "\n" + autoRepairDeployMarker + "\nAuto-repair: queued one bounded review attempt for this clean-checkout dependency failure."
	}
	blockedStatus := task.TaskStatusBlocked
	if _, err := s.taskSvc.UpdateTask(ctx, detail.ID, "system", task.UpdateTaskRequest{
		Status:       &blockedStatus,
		CompleteNote: &note,
	}); err != nil {
		log.Printf("[scrum-engine] task=%s set blocked after deploy error failed: %v", detail.ID, err)
	}
	if autoRepair {
		if updated, uErr := s.taskSvc.GetTaskDetail(ctx, detail.ID); uErr == nil && updated != nil {
			s.queueInboxTaskReview(ctx, updated)
		}
	}
	if detail.SourceRoomID != "" {
		s.publishInbox(detail.SourceRoomID)
	}
}

const (
	deployProductionFailMarker = "⚠️ Deploy production gagal"
	autoRepairDeployMarker     = "<!-- cuan-auto-repair-deploy -->"
)

// shouldAutoRepairDeployDependencyFailure allows at most one bounded review
// wakeup when a deploy script fails due to missing local dependencies in an
// isolated clean checkout. Auth/env/infra errors and repeated failures stay blocked.
func shouldAutoRepairDeployDependencyFailure(detail *task.TaskDetailResponse, deployErr error) bool {
	if detail == nil || deployErr == nil || detail.Status == task.TaskStatusDone {
		return false
	}
	if detail.ProjectID == "" || detail.SourceRoomID == "" {
		return false
	}
	if strings.Contains(detail.Instructions, autoRepairDeployMarker) || strings.Contains(detail.CompleteNote, autoRepairDeployMarker) {
		return false
	}
	return deploycoord.CleanCheckoutDependencyHint(deployErr.Error()) != ""
}

// handleRunnerAttemptCompleted processes the completion of an attempt (exit 0 or non-zero/failed),
// automatically triggering a Scrum Master / Chat Agent review turn in the associated chat room.
func (s *Server) handleRunnerAttemptCompleted(ctx context.Context, evt runner.AttemptCompletedEvent) {
	if s.taskSvc == nil || s.projectStudioRepo == nil || evt.TaskID == "" {
		return
	}

	detail, err := s.taskSvc.GetTaskDetail(ctx, evt.TaskID)
	if err != nil || detail == nil || detail.LatestAttempt == nil {
		return
	}

	// A stale completion must not review another attempt or canceled work.
	if detail.LatestAttempt.ID != evt.AttemptID || detail.LatestAttempt.Status != evt.Status || detail.Status == "cancelled" || detail.Status == "canceled" {
		return
	}
	if detail.Status == task.TaskStatusQueued {
		reviewStatus := task.TaskStatusReview
		if _, err := s.taskSvc.UpdateTask(ctx, detail.ID, "coordinator", task.UpdateTaskRequest{Status: &reviewStatus}); err == nil {
			detail.Status = reviewStatus
		}
	}

	// Resolve the target discussion/chat room
	targetRoomID := detail.SourceRoomID
	if targetRoomID == "" && evt.SourceRoomID != "" {
		targetRoomID = evt.SourceRoomID
	}
	if targetRoomID == "" {
		if launch, err := s.taskSvc.LatestLaunch(ctx, detail.ID); err == nil && launch != nil && launch.RoomID != "" {
			targetRoomID = launch.RoomID
		}
	}
	if targetRoomID == "" && s.projectStudioRepo != nil {
		if recentMap, err := s.projectStudioRepo.ListRecentMessages(ctx, 20); err == nil {
			taskPattern := "/tasks/" + detail.ID
			var earliestTime time.Time
			for rID, msgs := range recentMap {
				for _, m := range msgs {
					if strings.Contains(m.Content, taskPattern) {
						if targetRoomID == "" || m.CreatedAt.Before(earliestTime) {
							targetRoomID = rID
							earliestTime = m.CreatedAt
						}
					}
				}
			}
		}
	}
	// Background or system tasks without a dedicated chat room must NOT hijack
	// unrelated user conversations.
	if targetRoomID == "" {
		log.Printf("[ScrumEngine] Task %s is not bound to a chat room; skipping room notification", evt.TaskID)
		return
	}

	if detail.SourceRoomID == "" && targetRoomID != "" {
		detail.SourceRoomID = targetRoomID
		if s.taskSvc != nil {
			if _, err := s.taskSvc.UpdateTask(ctx, detail.ID, "coordinator", task.UpdateTaskRequest{SourceRoomID: &targetRoomID}); err != nil {
				log.Printf("[scrum-engine] task=%s bind source_room_id=%s failed: %v", detail.ID, targetRoomID, err)
			}
		}
	}

	// If task is already done, ensure the completion summary report is delivered
	if detail.Status == task.TaskStatusDone {
		s.ensureTaskCompletionDelivered(ctx, detail, targetRoomID)
		return
	}

	// Trigger autonomous task review in the room
	s.queueInboxTaskReview(ctx, detail)
}

func (s *Server) ensureTaskCompletionDelivered(ctx context.Context, detail *task.TaskDetailResponse, roomID string) {
	if s.projectStudioRepo == nil || detail == nil {
		return
	}
	targetRoom := roomID
	if targetRoom == "" {
		targetRoom = detail.SourceRoomID
	}
	if targetRoom == "" {
		return
	}
	msgID := delegationMessageID("task-completed-closing:" + detail.ID)
	if existing, err := s.projectStudioRepo.GetMessageByID(ctx, msgID); err == nil && existing != nil {
		log.Printf("[scrum_engine] skip completion delivery task=%s room=%s reason=existing_closing_msg msg=%s", detail.ID, targetRoom, msgID)
		return
	}
	// Single-bubble idempotency: verify whether a completion notification was already delivered to targetRoom
	msgs, err := s.projectStudioRepo.ListMessagesByRoomID(ctx, targetRoom)
	if err != nil {
		log.Printf("[scrum_engine] list messages failed for room=%s task=%s: %v", targetRoom, detail.ID, err)
	} else {
		for _, m := range msgs {
			if isVisibleAgentCompletionMessage(m, detail.ID) {
				log.Printf("[scrum_engine] skip completion delivery task=%s room=%s reason=matched_completion_bubble msg=%s author=%s", detail.ID, targetRoom, m.ID, m.AuthorType)
				return
			}
		}
	}
	if active, completed := s.postDoneRequestStatus(ctx, targetRoom, detail.ID); active || completed {
		log.Printf("[scrum_engine] skip completion delivery task=%s room=%s reason=post_done_request active=%v completed=%v", detail.ID, targetRoom, active, completed)
		return
	}
	summary := strings.TrimSpace(detail.Summary)
	if summary == "" {
		summary = "Pekerjaan telah diselesaikan dan diverifikasi."
	}
	imageIDs := s.taskDeliveredImageAttachmentIDs(ctx, &detail.Task, detail)
	var content string
	savedDraft := s.customerTaskSavedDraft(detail)
	if s.isCustomerRoom(ctx, targetRoom) && (savedDraft != "" || s.isConfirmedCustomerRoom(ctx, targetRoom)) {
		content = acceptedCustomerTaskResult(detail, summary, savedDraft)
	} else {
		// One closing-bubble formatter. This repair path used to hand-roll a
		// plain "sudah selesai dan diverifikasi" bubble, so a recovered
		// completion could not report live publication status or structured
		// evidence and it drifted from PostTaskCompletionMessage every time
		// that formatter grew a case (DevNull, approval plan, post-investigation
		// proposal). Route it through the same formatter instead.
		content = s.applyFallbackNextOptionsToContent(ctx, formatTaskCompletionForInboxWithOptions(detail, len(imageIDs) > 0, !hasExistingFollowupProposalInMessages(msgs, detail)), detail.ProjectID, detail.ID, "id")
	}
	content = encodeAttachmentMessage(content, imageIDs)
	authorID := "agent_cuan"
	authorName := "@cuan"
	if detail.AssignedAgent != "" {
		authorID = detail.AssignedAgent
		if s.agentRepo != nil {
			if ag, err := s.runtimeAgent(ctx, detail.AssignedAgent); err == nil && ag != nil && ag.Name != "" {
				authorName = ag.Name
			}
		}
	}
	now := time.Now().UTC()
	msg := &db.ProjectMessage{
		ID:         msgID,
		RoomID:     targetRoom,
		AuthorType: "agent",
		AuthorID:   authorID,
		AuthorName: authorName,
		Content:    content,
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	if err := s.projectStudioRepo.CreateMessage(ctx, msg); err != nil {
		log.Printf("[scrum_engine] create completion message failed for room=%s task=%s: %v", targetRoom, detail.ID, err)
		return
	}
	s.publishInbox(targetRoom)
}

// evaluateTaskDoDDeterministic performs autonomous deterministic DoD evaluation when
// language model responses are in plain text or during offline/fallback operations.
func evaluateTaskDoDDeterministic(d *task.TaskDetailResponse) inboxReviewEvaluation {
	if d == nil || d.LatestAttempt == nil {
		return inboxReviewEvaluation{
			Decision:    "blocked",
			Explanation: "Data tugas atau attempt tidak ditemukan.",
			Revision:    "",
		}
	}

	att := d.LatestAttempt
	if att.Status == task.AttemptStatusCanceled {
		return inboxReviewEvaluation{Decision: "blocked", Explanation: "Pekerjaan dibatalkan. Hasil dan kriteria selesai belum diverifikasi. Konteks task tersimpan; laporan ini tidak memulai ulang pekerjaan."}
	}
	isSuccess := inboxReviewExecutionSucceeded(d)

	if !isSuccess {
		errMsg := att.ErrorMessage
		if errMsg == "" {
			errMsg = "Eksekusi attempt runner keluar dengan kode kesalahan (non-zero)."
		}
		var exitCode int
		if att.ExitCode != nil {
			exitCode = *att.ExitCode
		}
		if att.Status == task.AttemptStatusInterrupted || runner.IsInfraFault(att.Status, att.ErrorMessage, exitCode) {
			return inboxReviewEvaluation{Decision: "blocked", Explanation: "Eksekusi terhenti sebelum hasilnya dapat diverifikasi."}
		}
		if taskRevisionAttemptCount(d) >= task.MaxAttemptsFor() {
			return inboxReviewEvaluation{Decision: "revise", Finding: "Hasil pekerjaan belum bisa dipastikan.", Explanation: inboxCorrectionLimitExplanation, RemainingWork: "verification", Revision: "Reassess the recorded failure and original acceptance criteria. Choose a concrete in-scope next step or a genuine external prerequisite; do not repeat the same failed approach or request renewed owner consent merely because of attempt count."}
		}
		return inboxReviewEvaluation{
			Decision:    "revise",
			Explanation: "Pengerjaan gagal sebelum hasilnya bisa diverifikasi.",
			Revision:    "Perbaiki kegagalan eksekusi pada attempt #" + strconv.Itoa(att.AttemptNumber) + ": " + errMsg,
		}
	}
	// Acceptance still uses the full saved checklist and report. The chat copy
	// is a readable outcome, not another copy of the internal review document.
	if len(detailAcceptanceGaps(d)) != 0 {
		return inboxReviewEvaluation{
			Decision:         "revise",
			RequestedOutcome: "unfinished",
			RemainingWork:    "implementation",
			Explanation:      "Hasil pekerjaan sudah dilaporkan, tetapi bukti pemeriksaannya belum lengkap.",
			Revision:         "Laporkan bukti pengujian konkret, verifikasi keluaran, dan penuhi seluruh kriteria Definition of Done sebelum menyatakan selesai.",
		}
	}
	return inboxReviewEvaluation{
		Decision:         "pass",
		RequestedOutcome: "completed",
		RemainingWork:    "none",
		Explanation:      "Pekerjaan sudah selesai dan diverifikasi.",
	}

}

// FinishReportedAttempt intentionally preserves the real PTY shutdown code. A
// nonzero exit is reviewable only with a matching final report, never a manually
// changed success state or an older attempt's report. Acceptance still needs DoD.
func inboxReviewExecutionSucceeded(d *task.TaskDetailResponse) bool {
	if d == nil || d.LatestAttempt == nil {
		return false
	}
	if d.LatestAttempt.Status == task.AttemptStatusSucceeded {
		a := d.LatestAttempt
		var final *task.TaskActivity
		for _, activity := range d.Activities {
			if activity != nil && activity.AttemptID != nil && *activity.AttemptID == a.ID && activity.ActivityType == "agent_report" && (final == nil || activity.CreatedAt.After(final.CreatedAt)) {
				final = activity
			}
		}
		if final != nil && final.NewStatus == task.TaskStatusBlocked {
			return false
		}
		if a.ExitCode == nil || *a.ExitCode == 0 {
			return true
		}
		return final != nil && (final.NewStatus == task.TaskStatusReview || final.NewStatus == task.TaskStatusDone) && strings.TrimSpace(d.Summary) != "" && strings.TrimSpace(d.CompleteNote) != ""
	}

	// If the latest attempt is not succeeded (e.g. native release workspace preparation failure),
	// check if a prior implementation attempt succeeded and has an approved source review or verification receipt.
	for i := len(d.Attempts) - 1; i >= 0; i-- {
		a := d.Attempts[i]
		if a == nil || a.Status != task.AttemptStatusSucceeded || a.CancelRequested || a.CanceledAt != nil {
			continue
		}
		if a.ExitCode != nil && *a.ExitCode != 0 {
			continue
		}
		var final *task.TaskActivity
		for _, activity := range d.Activities {
			if activity != nil && activity.AttemptID != nil && *activity.AttemptID == a.ID && activity.ActivityType == "agent_report" && (final == nil || activity.CreatedAt.After(final.CreatedAt)) {
				final = activity
			}
		}
		if final != nil && final.NewStatus == task.TaskStatusBlocked {
			continue
		}
		for _, act := range d.Activities {
			if act != nil && (act.ActivityType == "native_source_review_approved" || act.ActivityType == "verification_source_verified") {
				return true
			}
		}
	}
	return false
}
