package server

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"strings"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/scheduler"
	"github.com/buchin/cuan/internal/task"
)

// executeScheduledTask is the callback invoked whenever a ScheduledTask routine is triggered.
// It creates a real Cuan task bound to the specified project, and initiates execution via an agent.
const devNullShipLogPreflight = "Sebelum menyiapkan kartu persetujuan, pastikan sesi ini memiliki koneksi penandatanganan dev-null.sh yang eksplisit dan bisa diverifikasi. OAuth GitHub Cuan, script di repo, atau SSH agent/berkas ~/.ssh pada host bukan koneksi publikasi. Jika koneksi tidak tersedia, jangan buat kartu yang menjanjikan publikasi satu klik; laporkan bahwa draft siap tetapi publikasi memerlukan koneksi DevNull milik Owner di Integrations."
const devNullShipLogDelivery = devNullShipLogPreflight + " Simpan naskah lengkap dan blok cuan-approval dalam summary laporan task. Lampirkan paling banyak tiga gambar JPEG, PNG, atau WebP yang dipilih dari bukti yang valid melalui task report; setiap gambar maksimal 10 MB. Cuan membuat dan mengirim kartu persetujuan ke Inbox dari laporan yang diterima. Jangan mencoba mengirim pesan atau kartu langsung dari sesi task. Selesaikan laporan setelah naskah dan data persetujuan siap. Publikasi ke dev-null.sh memerlukan persetujuan Owner atas kartu tersebut."

func (s *Server) executeScheduledTask(ctx context.Context, schedTask *scheduler.ScheduledTask) error {
	if schedTask == nil {
		return fmt.Errorf("scheduled task cannot be nil")
	}
	if s.taskSvc == nil {
		return fmt.Errorf("task service is not available")
	}

	projectID := strings.TrimSpace(schedTask.ProjectID)
	if projectID == "" && s.projectSvc != nil {
		if p, err := s.projectSvc.EnsureDefault(ctx); err == nil && p != nil {
			projectID = p.ID
		}
	}

	author := "scheduler"
	ownerID := "owner"
	if s.authSvc != nil {
		if id, err := s.authSvc.OwnerID(ctx); err == nil && id != "" {
			author = id
			ownerID = id
		}
	}

	// A recurring routine fires on a schedule, not when the previous run's work
	// has been dealt with. Without this guard every day adds another task for the
	// same routine even while an earlier one is still queued, running, awaiting
	// review, or parked by a provider quota failure - the inbox then never
	// drains because stale instances pile up behind the single code lane. Skip
	// creating a duplicate instance while a prior one is still unresolved; the
	// next scheduled tick picks the work up once it is done or cancelled.
	if unresolved, err := s.unresolvedRoutineInstance(ctx, schedTask.Title); err == nil && unresolved != nil {
		if isDevNullShipLogTask(schedTask.Title, schedTask.Prompt) {
			if unresolved.Status == task.TaskStatusBlocked && unresolved.ExecutionCategory == task.ExecutionCategoryOps {
				detail, err := s.taskSvc.GetTaskDetail(ctx, unresolved.ID)
				if err != nil {
					return fmt.Errorf("load unresolved Daily Ship Log: %w", err)
				}
				if detail != nil && detail.LatestAttempt != nil && detail.LatestAttempt.Status == task.AttemptStatusSucceeded {
					s.queueInboxTaskReview(ctx, detail)
				}
			}
			if err := s.projectTaskReviewFindings(ctx, []*task.TaskItemResponse{unresolved}); err != nil {
				return fmt.Errorf("inspect Daily Ship Log recovery decision: %w", err)
			}
		}
		if err := s.recoverLegacyDevNullShipLog(ctx, schedTask, unresolved); err != nil {
			return err
		}
		log.Printf("[Scheduler] Routine %q (%s) skipped: task %s is still %s", schedTask.Title, schedTask.ID, unresolved.ID, unresolved.Status)
		return nil
	}

	targetAgent := db.AgentIDCuan
	instructions := schedTask.Prompt
	executionCategory := ""
	if isDevNullShipLogTask(schedTask.Title, schedTask.Prompt) {
		// A Daily Ship Log run prepares an approval proposal in Inbox. Posting is
		// a separate Owner-approved operation; this routine does not change code
		// or need the project-source verifier/release lane.
		executionCategory = task.ExecutionCategoryOps
		instructions = strings.TrimSpace(instructions) + "\n\nFormat Pengajuan Approval di Inbox:\n- Tulis ringkasan cerita siap posting dengan bahasa produk yang natural dan mudah dipahami (hindari jargon teknis internal seperti nama variabel, nama file skrip, atau istilah internal runner).\n- Akhiri teks postingan dengan CTA Sponsorware yang jelas sesuai bahasa postingan (misalnya: \"Ikuti progres build-nya atau dukung Cuan menuju open-source v1.0: https://cuan.work | https://github.com/buchin/cuan\" atau versi Inggris \"Follow the build or back Cuan toward open-source v1.0: https://cuan.work | https://github.com/buchin/cuan\").\n- Lampirkan hanya tangkapan layar UI yang benar-benar ada dan valid di folder screenshots/ via --artifact (atau pilih text-only jika perubahan murni backend).\n- Jangan sertakan header boilerplate atau instruksi balas teks manual; akhiri ringkasan dengan blok ```cuan-approval (sertakan \"execution_category\":\"ops\", \"approve_label\":\"Setuju & Posting\", dan \"action_note\":\"Menyetujui akan langsung memposting draft di atas ke dev-null.sh.\") agar pengguna dapat melihat preview postingan + gambar dan menyetujuinya dengan 1 klik." + "\n\n" + devNullShipLogDelivery
	}
	req := task.CreateTaskRequest{
		ProjectID:         projectID,
		Title:             schedTask.Title,
		Instructions:      instructions,
		ExecutionCategory: executionCategory,
		Priority:          task.PriorityNormal,
		Status:            task.TaskStatusQueued,
		AssignedAgent:     targetAgent,
	}
	if projectID != "" {
		req.ProjectIDs = []string{projectID}
	}

	created, err := s.taskSvc.CreateTask(ctx, author, req)
	if err != nil {
		log.Printf("[Scheduler] Failed to create task for routine %q (%s): %v", schedTask.Title, schedTask.ID, err)
		return fmt.Errorf("create task: %w", err)
	}

	if s.taskProjectRepo != nil && len(req.ProjectIDs) > 0 {
		_ = s.taskProjectRepo.SetTaskProjects(ctx, created.ID, req.ProjectIDs)
	}

	log.Printf("[Scheduler] Routine %q (%s) created task %s in project %s", schedTask.Title, schedTask.ID, created.ID, projectID)

	// Attempt immediate agent launch if terminal manager is configured
	if s.terminalManager != nil {
		response := &delegationResponse{header: make(http.Header)}
		request, _ := http.NewRequestWithContext(ctx, "POST", "http://localhost/internal-queued-launch", nil)
		s.runTaskAgent(response, request, created.ID, runTaskAgentPayload{
			RequestID: db.GenerateUUID(),
			AgentID:   targetAgent,
			RunnerID:  "cuan-runner",
			Prompt:    schedTask.Prompt,
		}, ownerID)

		if response.code != 200 && response.code != 0 && response.code != http.StatusAccepted {
			log.Printf("[Scheduler] Routine %s immediate agent dispatch note (status %d): %s; task remains queued for runner supervisor", schedTask.ID, response.code, response.body.String())
			if response.code == http.StatusConflict {
				// Concurrency busy: ensure a queued attempt exists for cuan-runner
				_, _ = s.taskSvc.CreateAttempt(ctx, created.ID, ownerID, task.CreateAttemptRequest{
					RunnerID:             "cuan-runner",
					AgentName:            targetAgent,
					InitializeQueuedTask: true,
				})
			}
		}
	}

	s.kickTaskLaunches()
	return nil
}

// recoverLegacyDevNullShipLog repairs the one-time lane mismatch created by
// older scheduler versions. Those tasks were persisted as code work even
// though their remaining deliverable is an Inbox approval proposal. The repair
// is gated on the routine identity, recorded cache failure, and coordinator
// replan decision; it never posts externally.
func (s *Server) recoverLegacyDevNullShipLog(ctx context.Context, schedTask *scheduler.ScheduledTask, unresolved *task.TaskItemResponse) error {
	if schedTask == nil || unresolved == nil || s.taskSvc == nil ||
		!isDevNullShipLogTask(schedTask.Title, schedTask.Prompt) ||
		unresolved.ExecutionCategory != task.ExecutionCategoryCode ||
		unresolved.Status != task.TaskStatusBlocked {
		return nil
	}
	detail, err := s.taskSvc.GetTaskDetail(ctx, unresolved.ID)
	if err != nil {
		return fmt.Errorf("load legacy Daily Ship Log task: %w", err)
	}
	if detail == nil || detail.Status != task.TaskStatusBlocked || detail.ExecutionCategory != task.ExecutionCategoryCode ||
		!isDevNullShipLogTask(detail.Title, detail.Instructions) {
		return nil
	}
	if currentTaskReviewAction(detail) != "replan" || detail.LatestAttempt == nil ||
		detail.LatestAttempt.Kind != "verification" || detail.LatestAttempt.Status != task.AttemptStatusFailed ||
		detail.LatestAttempt.ErrorMessage != "verification source or target commit is unavailable in the project cache" {
		return nil
	}
	for _, stage := range detail.RequiredStages {
		if strings.EqualFold(strings.TrimSpace(stage), task.StageImplement) {
			return nil
		}
	}
	// This exact recurring routine is defined by its approval-only contract.
	// Generic keyword inference treats words such as "buat ringkasan" (draft a
	// summary) as implementation, so the explicit absence of an implement stage
	// and the routine's verified identity are the stronger scope evidence here.
	ops := task.ExecutionCategoryOps
	if _, err := s.taskSvc.UpdateTask(ctx, detail.ID, "scheduler", task.UpdateTaskRequest{ExecutionCategory: &ops}); err != nil {
		return fmt.Errorf("repair legacy Daily Ship Log execution lane: %w", err)
	}
	log.Printf("[Scheduler] Repaired legacy Daily Ship Log task %s from code to ops after recorded verifier cache failure", detail.ID)

	if s.terminalManager == nil {
		return nil
	}
	ownerID := "owner"
	if s.authSvc != nil {
		if id, err := s.authSvc.OwnerID(ctx); err == nil && id != "" {
			ownerID = id
		}
	}
	response := &delegationResponse{header: make(http.Header)}
	request, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://localhost/internal-queued-launch", nil)
	s.runTaskAgent(response, request, detail.ID, runTaskAgentPayload{
		RequestID: db.GenerateUUID(),
		AgentID:   detail.AssignedAgent,
		RunnerID:  "cuan-runner",
		Revision:  "Verify the saved Daily Ship Log claims against current release and task evidence. " + devNullShipLogDelivery,
	}, ownerID)
	if response.code != http.StatusOK && response.code != http.StatusAccepted && response.code != http.StatusConflict {
		return fmt.Errorf("resume legacy Daily Ship Log task: status %d: %s", response.code, response.body.String())
	}
	return nil
}

// unresolvedRoutineInstance returns the most recent task created for this
// recurring routine title that has not reached a terminal state. Recurring
// routines (Daily Ship Log, routine maintenance) create a fresh task per run, so
// without this check five days of a parked routine become five stacked tasks
// competing for one code lane. A task that is queued, doing, review or blocked
// still represents unfinished work for the routine; only done/cancelled leave
// the routine free to create the next instance.
//
// A blocked instance bound to no room does not represent unfinished work, it
// represents abandoned work. Every recovery path that can act on a blocked task
// is scoped to its inbox room - the watchdog orchestrator, interruption
// recovery and the inspection planner all skip SourceRoomID == "" - so nothing
// will ever re-examine a roomless blocked instance and the owner has no room in
// which to be asked about it. Counting it as unresolved stopped the routine on
// every tick with no way out: production routine sch_43b4a3eccc3e8d30 parked
// this way on 2026-12-07 after its attempt lost its lease before a room was
// attached, and never ran again. Room-bound blocked work is still genuine
// unfinished work and keeps suppressing a duplicate instance.
func (s *Server) unresolvedRoutineInstance(ctx context.Context, title string) (*task.TaskItemResponse, error) {
	title = strings.TrimSpace(title)
	if title == "" || s.taskSvc == nil {
		return nil, nil
	}
	open, err := s.taskSvc.ListTasks(ctx, task.TaskFilter{
		Status: task.TaskStatusQueued,
	})
	if err != nil {
		return nil, err
	}
	for _, status := range []string{task.TaskStatusDoing, task.TaskStatusReview, task.TaskStatusBlocked} {
		more, listErr := s.taskSvc.ListTasks(ctx, task.TaskFilter{Status: status})
		if listErr != nil {
			return nil, listErr
		}
		open = append(open, more...)
	}
	var latest *task.TaskItemResponse
	for _, item := range open {
		if item == nil || strings.TrimSpace(item.Title) != title {
			continue
		}
		if item.Status == task.TaskStatusBlocked && strings.TrimSpace(item.SourceRoomID) == "" {
			continue
		}
		if latest == nil || item.CreatedAt.After(latest.CreatedAt) {
			latest = item
		}
	}
	return latest, nil
}
