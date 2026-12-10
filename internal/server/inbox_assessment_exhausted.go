package server

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

// assessmentExhaustedActivity records that the saved review already consumed its
// re-assessment key for this attempt and evidence digest. Without a written
// receipt, the room would repeat the same passive sentence on every owner turn
// with no way to tell whether anything was ever scheduled.
const assessmentExhaustedActivity = "review_assessment_exhausted"

func assessmentExhaustedEventID(taskID, attemptID string) string {
	return taskActivityID("assessment-exhausted", taskID, attemptID)
}

// noteAssessmentExhausted writes the receipt once per attempt. It returns the
// owner-facing message that replaces the old dead-end sentence.
func (s *Server) noteAssessmentExhausted(ctx context.Context, d *task.TaskDetailResponse) string {
	if d == nil || d.LatestAttempt == nil || s.taskSvc == nil {
		return assessmentExhaustedMessage(d)
	}
	attemptID := d.LatestAttempt.ID
	eventID := assessmentExhaustedEventID(d.ID, attemptID)
	seen := false
	for _, event := range d.Activities {
		if event != nil && event.ID == eventID {
			seen = true
			break
		}
	}
	if !seen {
		if store := s.taskSvc.Store(); store != nil {
			_ = store.CreateActivity(ctx, &task.TaskActivity{
				ID:           eventID,
				TaskID:       d.ID,
				AttemptID:    &attemptID,
				ActivityType: assessmentExhaustedActivity,
				Author:       "coordinator",
				NewStatus:    "exhausted",
				Message:      "The saved review already used its re-assessment for this attempt and evidence. No further automatic assessment is available until new evidence arrives or the platform release changes.",
				CreatedAt:    time.Now().UTC(),
			})
		}
	}
	return assessmentExhaustedMessage(d)
}

// assessmentExhaustedMessage is deliberately not the old passive sentence. It
// says what is stuck, why it cannot self-retry, and what will actually move it:
// new evidence, a platform fix, or the owner's own decision.
func assessmentExhaustedMessage(d *task.TaskDetailResponse) string {
	link := ""
	if d != nil && d.ID != "" {
		link = "\n\n[View work](" + taskWebPath(d.ProjectID, d.ID) + ")"
	}
	reason := "Pemeriksaan mandiri untuk hasil ini sudah dipakai dan tidak bisa diulang otomatis dengan bukti yang sama."
	if d != nil && d.CommitSHA != "" {
		reason = "Hasil kode untuk komit ini sudah diperiksa dan pemeriksaan ulang dengan bukti yang sama tidak akan mengubah apa pun."
	}
	return fmt.Sprintf("%s Cuan akan mencoba lagi otomatis setelah ada perbaikan platform atau bukti baru, atau Anda bisa meninjaunya langsung.%s", reason, link)
}

// notifyAssessmentExhausted posts the honest message to the room exactly once
// per attempt, so repeated owner turns do not accumulate identical bubbles.
func (s *Server) notifyAssessmentExhausted(ctx context.Context, q db.InboxRequest, d *task.TaskDetailResponse) string {
	message := s.noteAssessmentExhausted(ctx, d)
	if s.projectStudioRepo == nil || q.RoomID == "" || d == nil || d.LatestAttempt == nil {
		return message
	}
	marker := assessmentExhaustedEventID(d.ID, d.LatestAttempt.ID)
	existing, err := s.projectStudioRepo.ListMessagesByRoomID(ctx, q.RoomID)
	if err == nil {
		for _, m := range existing {
			if containsAll(m.Content, marker) {
				return message
			}
		}
	}
	content := message + "\n\n<!-- " + marker + " -->"
	msg := newInternalAgentMessage(q.RoomID, q.AgentID, content)
	msg.ID = delegationMessageID(marker)
	if err := s.projectStudioRepo.CreateMessage(ctx, msg); err == nil {
		s.publishInbox(q.RoomID)
	}
	return message
}

func containsAll(content, needle string) bool {
	return needle != "" && strings.Contains(content, needle)
}
