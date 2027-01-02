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
	"github.com/buchin/cuan/internal/task"
)

// Autonomous recovery is only trustworthy if repeated failure stops it. This
// breaker counts recorded outcomes for one (task, cause) pair from the task
// activity stream, so the verdict survives restarts and cannot be reset by a
// deployment — the exact conditions under which a runaway loop would otherwise
// start.
const (
	// releaseReEvaluationActivity is written before each attempt.
	releaseReEvaluationActivity = "release_reevaluation"
	// releaseReEvaluationOutcome is written after each attempt succeeds/fails.
	releaseReEvaluationOutcome = "release_reevaluation_outcome"
	// recoveryBreakerLimit is the number of distinct releases that may each be
	// tried once before the sweep stops for this cause and escalates instead.
	//
	// Two is too aggressive for a platform that ships several releases a day and
	// cannot tell whether a release fixed the cause: it permanently pinned a task
	// that a later release actually repaired. Three keeps the sweep bounded while
	// still letting a real fix land. Within one release the bound stays exactly
	// one attempt per (task, cause), so this never becomes a loop.
	recoveryBreakerLimit = 3
)

func recoveryOutcomeEventID(taskID string, cause inboxRecoveryCause, release, outcome string) string {
	return taskActivityID("release-reeval-outcome", taskID, string(cause), release, outcome)
}

// recordReleaseReEvaluationOutcome stores the observed result so the breaker can
// decide without re-running anything. Failure and success are both recorded:
// a success must clear the streak, otherwise an old failure would later trip the
// breaker on unrelated work.
func (s *Server) recordReleaseReEvaluationOutcome(ctx context.Context, d *task.TaskDetailResponse, cause inboxRecoveryCause, release string, ok bool) {
	if d == nil || s.taskSvc == nil || release == "" {
		return
	}
	store := s.taskSvc.Store()
	if store == nil {
		return
	}
	outcome := "failed"
	message := "Automatic re-evaluation did not change the outcome. The recorded failure still stands."
	if ok {
		outcome = "succeeded"
		message = "Automatic re-evaluation was accepted; the task left the blocked state."
	}
	var attemptID *string
	if d.LatestAttempt != nil && d.LatestAttempt.ID != "" {
		id := d.LatestAttempt.ID
		attemptID = &id
	}
	payload, marshalErr := json.Marshal(recoveryReceipt{Cause: string(cause), Release: release, Outcome: outcome})
	if marshalErr != nil {
		return
	}
	if err := store.CreateActivity(ctx, &task.TaskActivity{
		ID:           recoveryOutcomeEventID(d.ID, cause, release, outcome),
		TaskID:       d.ID,
		AttemptID:    attemptID,
		ActivityType: releaseReEvaluationOutcome,
		Author:       "watchdog",
		NewStatus:    outcome,
		Message:      string(payload) + "\n" + message,
		CreatedAt:    time.Now().UTC(),
	}); err != nil {
		log.Printf("[release-reeval] record outcome failed task=%s cause=%s release=%s outcome=%s: %v", d.ID, cause, release, outcome, err)
	}
}

// releaseReEvaluationStreak counts consecutive failed re-evaluations for this
// task and cause, oldest first, counting each release at most once. A success
// means the task recovered, so it resets the chain — otherwise an old failure
// would later trip the breaker on unrelated work.
func (s *Server) releaseReEvaluationStreak(d *task.TaskDetailResponse, cause inboxRecoveryCause) int {
	if d == nil {
		return 0
	}
	type outcome struct {
		release string
		ok      bool
		at      time.Time
	}
	var events []outcome
	for _, event := range d.Activities {
		if event == nil || event.ActivityType != releaseReEvaluationOutcome {
			continue
		}
		var receipt recoveryReceipt
		if json.Unmarshal([]byte(firstLine(event.Message)), &receipt) != nil {
			// An older outcome receipt (pre-payload) still proves a failed
			// re-evaluation happened, but it cannot name its release or cause. It is
			// counted only for the cause the attempt itself proves, otherwise the
			// breaker would silently ignore real failures recorded before the
			// payload existed.
			if event.NewStatus == "failed" && legacyOutcomeCause(d) == cause {
				events = append(events, outcome{release: "legacy:" + event.ID, ok: false, at: event.CreatedAt})
			}
			continue
		}
		if receipt.Cause != string(cause) || receipt.Release == "" {
			continue
		}
		events = append(events, outcome{release: receipt.Release, ok: event.NewStatus == "succeeded", at: event.CreatedAt})
	}
	sort.SliceStable(events, func(i, j int) bool { return events[i].at.Before(events[j].at) })

	streak := 0
	counted := map[string]struct{}{}
	for _, e := range events {
		if e.ok {
			streak = 0
			counted = map[string]struct{}{}
			continue
		}
		// Each legacy receipt has no release identity, so it gets its own key and
		// counts once; otherwise two old failures would collapse into one.
		if _, seen := counted[e.release]; seen {
			continue
		}
		counted[e.release] = struct{}{}
		streak++
	}
	return streak
}

// legacyOutcomeCause derives the cause a pre-payload receipt belonged to from the
// attempt itself, so old receipts are not silently discarded.
func legacyOutcomeCause(d *task.TaskDetailResponse) inboxRecoveryCause {
	if d == nil || d.LatestAttempt == nil {
		return recoveryCauseUnclassified
	}
	a := d.LatestAttempt
	// A usage limit is a capacity fact, not a platform fault: say so instead of
	// the generic "gangguan sistem" wording. The attempt message is Cuan's own
	// contract text (runner run_attempt), so this does not depend on provider
	// phrasing.
	if strings.Contains(a.ErrorMessage, "reported a usage limit") {
		return recoveryCauseCapacity
	}
	if a.Status == task.AttemptStatusInterrupted || attemptIsInfraFault(a) || task.TransportStoppedVerification(a) {
		return recoveryCauseInterruption
	}
	if diagnosedStorageInterruption(d, a) {
		return recoveryCauseStorage
	}
	if assessment, found := reviewAssessment(d, ""); found && pendingPublicationFromAssessment(assessment) {
		return recoveryCausePublication
	}
	return recoveryCauseUnclassified
}

// recoveryBreakerOpen reports whether automatic recovery must stop for this
// task and cause. Escalation is a single owner-facing card, not a retry.
func (s *Server) recoveryBreakerOpen(d *task.TaskDetailResponse, cause inboxRecoveryCause) bool {
	return s.releaseReEvaluationStreak(d, cause) >= recoveryBreakerLimit
}

// escalateRecoveryBreaker posts exactly one plain-language message per
// (task, cause) so the owner knows the system stopped, why, and what it needs.
func (s *Server) escalateRecoveryBreaker(ctx context.Context, d *task.TaskDetailResponse, cause inboxRecoveryCause) {
	if d == nil || s.projectStudioRepo == nil || d.SourceRoomID == "" {
		return
	}
	if d.Status == task.TaskStatusDone || d.Status == "cancelled" || d.Status == "canceled" {
		return
	}
	// While sibling batch tasks are still active or queued, surface the paused
	// state and Resume action inline on this task's row inside Daftar kerja
	// instead of interrupting the chat with a separate duplicate bubble.
	if s.hasActiveSiblingTask(ctx, d.SourceRoomID, d.ID) {
		log.Printf("[Watchdog] recovery breaker open for task %s cause %s (suppressed separate bubble while sibling batch tasks are active)", d.ID, cause)
		return
	}
	key := "recovery-breaker:" + d.ID + ":" + string(cause)
	messages, err := s.projectStudioRepo.ListMessagesByRoomID(ctx, d.SourceRoomID)
	if err == nil {
		for _, m := range messages {
			if strings.Contains(m.Content, key) {
				return // Already escalated for this cause.
			}
		}
	}
	reason := recoveryCauseOwnerMessageForTask(d, cause)
	heading := "Pekerjaan berhenti sementara."
	if title := strings.TrimSpace(d.Title); title != "" {
		heading = fmt.Sprintf("**%s** berhenti sementara.", title)
	}
	content := fmt.Sprintf("%s\n\n%s\n\n[Lihat pekerjaan](%s)\n\n<!-- %s -->",
		heading, reason, taskWebPath(d.ProjectID, d.ID), key)
	if !s.isCustomerRoom(ctx, d.SourceRoomID) {
		content += formatNextOptionsOrStopFence([]InboxPromptOption{
			{ID: "retry_task", Label: "Lanjutkan", Variant: "primary"},
		}, "id")
	}
	msg := newInternalAgentMessage(d.SourceRoomID, d.AssignedAgent, content)
	populateMessagePromptChoices(msg)
	if err := s.projectStudioRepo.CreateMessage(ctx, msg); err == nil {
		s.publishInbox(d.SourceRoomID)
	}
	log.Printf("[Watchdog] recovery breaker open for task %s cause %s", d.ID, cause)
}

func recoveryCauseOwnerMessageForTask(d *task.TaskDetailResponse, cause inboxRecoveryCause) string {
	if cause == recoveryCausePublication && d != nil {
		if assessment, found := reviewAssessment(d, ""); found && assessment.SourceReview == "pass" && assessment.RemainingWork == "publication" {
			return "Hasil pekerjaan sudah lolos pemeriksaan, tetapi rilis otomatisnya belum berhasil setelah beberapa kali percobaan."
		}
		if assessment, found := reviewAssessment(d, ""); found {
			if finding := strings.TrimSpace(enrichGenericPublicationGap(strings.TrimSpace(assessment.Finding), d)); finding != "" {
				return finding
			}
		}
		return "Pekerjaan belum bisa dirilis karena masih ada bagian yang perlu diverifikasi atau diperbaiki, dan percobaan otomatis belum berhasil."
	}
	return recoveryCauseOwnerMessage(cause)
}

// recoveryCauseOwnerMessage explains, in business language, why the system
// stopped and what the owner can do. No stack traces, no internal jargon.
func recoveryCauseOwnerMessage(cause inboxRecoveryCause) string {
	switch cause {
	case recoveryCausePublication:
		return "Pekerjaan belum bisa dirilis otomatis setelah beberapa kali percobaan."
	case recoveryCauseInterruption:
		return "Pekerjaan sempat terhenti karena gangguan sistem, dan percobaan otomatis belum berhasil."
	case recoveryCauseStorage:
		return "Penyimpanan server sempat penuh sehingga pekerjaan terhenti, dan percobaan otomatis belum berhasil."
	case recoveryCauseCapacity:
		return "Kapasitas AI sedang habis: akun yang tersedia terkena batas pemakaian, jadi pekerjaan berhenti sementara. Pekerjaan tersimpan dan bisa dilanjutkan saat kapasitas kembali."
	case recoveryCauseTransport:
		return "Koneksi ke penyedia AI sempat gagal, dan percobaan otomatis belum berhasil."
	case recoveryCausePlatformSetup:
		return "Lingkungan eksekusi sempat gagal disiapkan sebelum pekerjaan berjalan, dan percobaan otomatis belum berhasil."
	}
	return "Cuan menghentikan percobaan otomatis karena kendalanya belum bisa diselesaikan sendiri."
}

// recoveryCauseOwnerNextStep answers the question the escalation creates: what
// can the owner actually do now. Without it the breaker posted a dead-end
// notice — the task stayed blocked and its conversation stayed open with
// nothing to tap or answer (production: a goal-loop task sat this way for
// hours after two infrastructure interruptions).
func recoveryCauseOwnerNextStep(cause inboxRecoveryCause, _ string) string {
	switch cause {
	case recoveryCausePublication:
		return "Tekan **Lanjutkan** untuk mencoba lagi dari progres yang tersimpan, atau balas di sini kalau ingin mengubah lingkupnya."
	case recoveryCauseCapacity:
		return "Kalau kapasitas sudah kembali, balas `lanjutkan` untuk memulai satu percobaan baru dari progres yang tersimpan."
	}
	return "Balas `lanjutkan` untuk memulai satu percobaan baru dari progres yang tersimpan, atau balas dengan lingkup yang ingin diubah."
}

// newInternalAgentMessage builds the agent-authored message used for breaker
// escalation. Kept small so escalation never invents a new message shape.
func newInternalAgentMessage(roomID, agentID, content string) *db.ProjectMessage {
	if agentID == "" {
		agentID = "agent_cuan"
	}
	now := time.Now().UTC()
	return &db.ProjectMessage{
		ID:         db.GenerateUUID(),
		RoomID:     roomID,
		AuthorType: "agent",
		AuthorID:   agentID,
		AuthorName: "Cuan",
		Content:    content,
		CreatedAt:  now,
		UpdatedAt:  now,
	}
}

// firstLine returns the first line of a message, where structured payloads are
// stored so the human-readable explanation can follow on later lines.
func firstLine(message string) string {
	if idx := strings.IndexByte(message, '\n'); idx >= 0 {
		return message[:idx]
	}
	return message
}
