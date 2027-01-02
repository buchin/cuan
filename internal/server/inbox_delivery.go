package server

import (
	"context"
	"log"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

// Durable messages act as delivery receipts. Reconnect/restart cannot duplicate
// notifications; the dispatcher never restarts a terminal attempt.
type inboxDeliveryDiagnosticKey struct{}

// inboxLegacyAuditInterval bounds the historical-acceptance repair sweeps to one
// pass per interval. They repair already-recorded task history and have
// candidates that never converge, so running them on the 5s delivery tick
// re-reads the same rows indefinitely and starves live delivery.
const inboxLegacyAuditInterval = 60

func (s *Server) inboxLegacyAuditDue(now int64) bool {
	due := s.inboxLegacyAuditNext.Load()
	if due > now {
		return false
	}
	return s.inboxLegacyAuditNext.CompareAndSwap(due, now+inboxLegacyAuditInterval)
}

func (s *Server) deliverInboxTaskUpdates(ctx context.Context) {
	if !s.executesInbox() || s.taskSvc == nil || s.projectStudioRepo == nil {
		return
	}
	// Single-flight guard: overlap between watchdog and kickInboxTaskUpdates
	// multiplies expensive Git publication checks under load. The in-process
	// mutex only covers one server; every live worker generation (including a
	// stale one left running across deploys) otherwise runs its own copy of
	// this scan. A database advisory lock bounds the whole cluster to one scan.
	release, ok := s.acquireInboxDeliveryLease(ctx)
	if !ok {
		return
	}
	defer release()
	started := time.Now()
	stage, currentTask := "scope_audit", ""
	candidates, examined := 0, 0
	now := time.Now().Unix()
	next := s.inboxDeliveryDiagnosticNext.Load()
	periodic := next <= now && s.inboxDeliveryDiagnosticNext.CompareAndSwap(next, now+60)
	ctx = context.WithValue(ctx, inboxDeliveryDiagnosticKey{}, periodic)
	defer func() {
		if elapsed := time.Since(started); periodic || elapsed >= 5*time.Second || ctx.Err() != nil {
			// Fixed stage codes and IDs only: no prompts, credentials, reports,
			// provider errors, or conversation content enter infrastructure logs.
			log.Printf("inbox delivery scan stage=%s task=%s candidates=%d examined=%d duration_ms=%d interrupted=%t", stage, currentTask, candidates, examined, elapsed.Milliseconds(), ctx.Err() != nil)
		}
	}()
	s.reconcileLegacyScopeAcceptances(ctx)
	stage = "phase_handoffs"
	s.recoverPhaseHandoffs(ctx)
	stage = "customer_replies"
	s.queueAcceptedCustomerReplies(ctx)
	stage = "candidate_discovery"
	items, err := s.taskSvc.InboxDeliveryTasks(ctx)
	if err != nil {
		stage = "candidate_discovery_unavailable"
		return
	}
	candidates = len(items)
	for _, item := range items {
		stage, currentTask = "task_detail", item.ID
		if ctx.Err() != nil {
			return
		}
		if item.SourceRoomID == "" || !strings.HasPrefix(item.Instructions, "Cuan managed delegation v1.\n") {
			continue
		}
		if item.Status == task.TaskStatusCancelled || item.Status == "canceled" {
			launch, lErr := s.taskSvc.LatestLaunch(ctx, item.ID)
			if lErr == nil && !s.cancelledLaunchNeedsOutcomeDelivery(ctx, launch) {
				continue
			}
		}
		if item.Status == task.TaskStatusDone {
			if strings.TrimSpace(item.Summary) == "" || strings.TrimSpace(item.CompleteNote) == "" {
				continue
			}
			recordedID := delegationMessageID("recorded-completion:" + item.ID + ":" + item.UpdatedAt.UTC().Format(time.RFC3339Nano))
			if existing, mErr := s.projectStudioRepo.GetMessageByID(ctx, recordedID); mErr == nil && existing != nil {
				continue
			}
		}
		examined++
		detail, err := s.taskSvc.GetTaskDetail(ctx, item.ID)
		stage = "task_recovery"
		if err == nil && detail.Status == task.TaskStatusDone && detail.LatestAttempt != nil {
			_ = s.PostTaskCompletionMessage(ctx, &detail.Task)
			continue
		}
		if err == nil {
			s.recoverTerminalVerificationArtifacts(ctx, detail)
		}
		if err == nil {
			if launch, e := s.taskSvc.LatestLaunch(ctx, item.ID); e == nil && launch != nil && (launch.State == "stopped" || launch.State == "cancelled") {
				if s.recoverUnstartedInboxTask(ctx, detail, *launch) {
					continue
				}
				shouldReport := true
				if launch.State == "stopped" && detail != nil {
					recorded, readErr := s.launchOwnsLatestAttempt(ctx, launch, detail)
					if readErr != nil || recorded {
						shouldReport = false
					}
					if a := detail.LatestAttempt; a != nil && (a.Status == task.AttemptStatusRunning || a.Status == task.AttemptStatusQueued) {
						shouldReport = false
					}
					if detail.Status == task.TaskStatusReview || detail.Status == task.TaskStatusDone {
						shouldReport = false
					}
					if detail.LatestAttempt != nil && detail.LatestAttempt.Status == "succeeded" {
						shouldReport = false
					}
				}
				if launch.State == "stopped" && isSuppressedStoppedLaunchReason(launch.SafeError) {
					shouldReport = false
				}
				if shouldReport {
					reason := launch.SafeError
					if reason == "The original user authorization is unavailable or cancelled." {
						reason = "Izin awal tugas ini tidak ditemukan atau sudah dibatalkan. Kirim pesan baru jika ingin melanjutkan."
					}
					text := "Pekerjaan telah dihentikan: " + reason + "\n\n[View work](" + taskWebPath(item.ProjectID, item.ID) + ")"
					if launch.State == "cancelled" {
						text = "Pekerjaan dalam antrean dibatalkan. Tidak ada proses yang dijalankan.\n\n[View work](" + taskWebPath(item.ProjectID, item.ID) + ")"
					}
					s.publishTaskLaunchOutcome(ctx, *launch, launch.State, text)
				}
			}
		}
		if err == nil && detail.LatestAttempt == nil && detail.Status == task.TaskStatusDone && strings.TrimSpace(detail.Summary) != "" && strings.TrimSpace(detail.CompleteNote) != "" {
			// The owner can complete saved work outside an agent session (for example
			// repairing project setup). Deliver that recorded result without inventing
			// an execution attempt or replaying its previously stopped launch.
			id := delegationMessageID("recorded-completion:" + detail.ID + ":" + detail.UpdatedAt.UTC().Format(time.RFC3339Nano))
			if existing, _ := s.projectStudioRepo.GetMessageByID(ctx, id); existing == nil {
				now := time.Now().UTC()
				message := &db.ProjectMessage{ID: id, RoomID: detail.SourceRoomID, AuthorType: "system", AuthorID: "cuan_system_lifecycle", AuthorName: "Cuan", Content: "Pekerjaan ditandai selesai.\n\n" + detail.Summary + "\n\n[View work](" + taskWebPath(detail.ProjectID, detail.ID) + ")", CreatedAt: now, UpdatedAt: now}
				if s.projectStudioRepo.CreateMessage(ctx, message) == nil {
					s.publishInbox(detail.SourceRoomID)
				}
			}
		}
		if err != nil || detail.LatestAttempt == nil {
			continue
		}
		if detail.LatestAttempt.Status != "running" && detail.LatestAttempt.Status != "queued" {
			stage = "coordinator_review"
			s.queueInboxTaskReview(ctx, detail)
		}

	}
	// Give live delivery the scan's time budget first. Historical audits
	// keep their cadence and run under the same cluster-wide delivery lease.
	currentTask = ""
	if ctx.Err() == nil && s.inboxLegacyAuditDue(time.Now().Unix()) {
		stage = "operational_audit"
		s.reconcileOperationalAcceptances(ctx)
		stage = "visual_audit"
		s.reconcileVisualAcceptances(ctx)
		stage = "publication_audit"
		s.reconcileLegacyPublicationAcceptances(ctx)
	}
	stage, currentTask = "completed", ""
}

// cancelledLaunchNeedsOutcomeDelivery reports whether a cancelled task still needs
// GetTaskDetail because its latest stopped/cancelled launch has an unposted outcome.
func (s *Server) cancelledLaunchNeedsOutcomeDelivery(ctx context.Context, launch *task.TaskLaunch) bool {
	if launch == nil || (launch.State != "stopped" && launch.State != "cancelled") {
		return false
	}
	if launch.State == "stopped" && isSuppressedStoppedLaunchReason(launch.SafeError) {
		return false
	}
	msgID := delegationMessageID("launch-outcome:" + launch.ID + ":" + launch.State)
	if existing, err := s.projectStudioRepo.GetMessageByID(ctx, msgID); err == nil && existing != nil {
		return false
	}
	return true
}

