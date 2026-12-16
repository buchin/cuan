package server

import (
	"context"
	"encoding/json"
	"errors"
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
	_ = store.CreateActivity(ctx, &task.TaskActivity{
		ID:           recoveryOutcomeEventID(d.ID, cause, release, outcome),
		TaskID:       d.ID,
		AttemptID:    attemptID,
		ActivityType: releaseReEvaluationOutcome,
		Author:       "watchdog",
		NewStatus:    outcome,
		Message:      string(payload) + "\n" + message,
		CreatedAt:    time.Now().UTC(),
	})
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
	if d == nil || s.taskSvc == nil || s.projectStudioRepo == nil || d.SourceRoomID == "" {
		return
	}
	key := "recovery-breaker:" + d.ID + ":" + string(cause)
	receiptID := taskActivityID("recovery-breaker-notice", d.ID, string(cause), d.SourceRoomID)
	for _, event := range d.Activities {
		if event != nil && event.ID == receiptID {
			return
		}
	}

	// Older notices used random IDs. Check the room once when there is no
	// receipt, so upgrading does not repeat an earlier escalation.
	messages, err := s.projectStudioRepo.ListMessagesByRoomID(ctx, d.SourceRoomID)
	if err != nil {
		log.Printf("[Watchdog] inspect recovery notices for task %s: %v", d.ID, err)
		return
	}
	messageID := ""
	for _, m := range messages {
		if m.AuthorType == "agent" && strings.Contains(m.Content, "<!-- "+key+" -->") {
			messageID = m.ID
			break
		}
	}
	if messageID == "" {
		content := fmt.Sprintf("%s\n\nCuan berhenti mencoba otomatis agar tidak mengulang kesalahan yang sama. Pekerjaan dan hasil yang sudah ada tetap tersimpan.\n\n%s\n\n[Lihat pekerjaan](%s)\n\n<!-- %s -->",
			recoveryCauseOwnerMessage(cause), recoveryCauseOwnerNextStep(cause, d.ProjectID), taskWebPath(d.ProjectID, d.ID), key)
		msg := newInternalAgentMessage(d.SourceRoomID, d.AssignedAgent, content)
		msg.ID = delegationMessageID(key + ":" + d.SourceRoomID)
		err := s.projectStudioRepo.CreateMessage(ctx, msg)
		if err != nil && !errors.Is(err, db.ErrDuplicateMessage) {
			log.Printf("[Watchdog] post recovery notice for task %s: %v", d.ID, err)
			return
		}
		if err == nil {
			s.publishInbox(d.SourceRoomID)
		}
		messageID = msg.ID
	}
	if err := s.taskSvc.Store().CreateActivity(ctx, &task.TaskActivity{
		ID: receiptID, TaskID: d.ID, ActivityType: "recovery_breaker_notice",
		Author: "watchdog", Message: messageID, CreatedAt: time.Now().UTC(),
	}); err != nil {
		log.Printf("[Watchdog] save recovery notice receipt for task %s: %v", d.ID, err)
	}
}

// recoveryCauseOwnerMessage explains, in business language, why the system
// stopped and what the owner can do. No stack traces, no internal jargon.
func recoveryCauseOwnerMessage(cause inboxRecoveryCause) string {
	switch cause {
	case recoveryCausePublication:
		return "Hasil pekerjaan sudah lolos pemeriksaan, tetapi rilisnya belum bisa diterapkan otomatis dan dua kali percobaan belum berhasil."
	case recoveryCauseInterruption:
		return "Pekerjaan sempat terhenti, dan percobaan pemulihan otomatis belum berhasil."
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
func recoveryCauseOwnerNextStep(cause inboxRecoveryCause, projectID string) string {
	switch cause {
	case recoveryCausePublication:
		if projectID != "" {
			return fmt.Sprintf("Balas di sini dengan keputusan Anda, atau atur target publikasi di [Pengaturan Proyek](/projects/%s/settings).", projectID)
		}
		return "Balas di sini dengan keputusan Anda untuk melanjutkan rilisnya."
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
