package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

// inboxRoomSplitAction lets the coordinator separate a topic, proposal or piece
// of work into its own conversation without asking the owner to create a room
// or copy the context by hand.
type inboxRoomSplitAction struct {
	Title   string `json:"title"`
	Context string `json:"context,omitempty"`
	TaskID  string `json:"task_id,omitempty"`
}

func parseInboxRoomSplit(content string) (string, *inboxRoomSplitAction, error) {
	const marker = "```cuan-room-split\n"
	normalized := strings.TrimSpace(strings.ReplaceAll(content, "\r\n", "\n"))
	start := strings.Index(normalized, marker)
	if start < 0 {
		return content, nil, nil
	}
	bad := errors.New("Invalid room split action.")
	if strings.Count(normalized, marker) != 1 || !strings.HasSuffix(normalized, "```") {
		return "", nil, bad
	}
	raw := normalized[start+len(marker) : len(normalized)-3]
	var a inboxRoomSplitAction
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if len(raw) > 32000 || decoder.Decode(&a) != nil {
		return "", nil, bad
	}
	if decoder.Decode(new(any)) != io.EOF {
		return "", nil, bad
	}
	a.Title = strings.TrimSpace(a.Title)
	a.Context = strings.TrimSpace(a.Context)
	a.TaskID = strings.TrimSpace(a.TaskID)
	if a.Title == "" || len([]rune(a.Title)) > 200 || len([]rune(a.Context)) > 6000 {
		return "", nil, bad
	}
	return strings.TrimSpace(normalized[:start]), &a, nil
}

// roomSplitProject resolves the project the new room belongs to. A room pinned
// to a project keeps that project and rejects work from elsewhere; an unpinned
// (default) source room follows the work's own project.
func roomSplitProject(detail *task.TaskDetailResponse, sourceProject string) (string, bool) {
	if detail == nil {
		return sourceProject, true
	}
	if detail.ProjectID == sourceProject {
		return sourceProject, true
	}
	for _, id := range detail.ProjectIDs {
		if id == sourceProject {
			return sourceProject, true
		}
	}
	if sourceProject == "default" && strings.TrimSpace(detail.ProjectID) != "" {
		return detail.ProjectID, true
	}
	return "", false
}

func inboxRoomSplitSeed(source *db.ProjectRoom, action *inboxRoomSplitAction, detail *task.TaskDetailResponse) string {
	var b strings.Builder
	b.WriteString("**Topik ini dipisahkan dari [percakapan asal](/inbox/" + source.ID + ")**")
	if action.Context != "" {
		b.WriteString("\n\n" + action.Context)
	}
	if detail != nil {
		b.WriteString(fmt.Sprintf("\n\nPekerjaan terkait: [%s](/tasks/%s)", detail.Title, detail.ID))
	}
	return b.String()
}

// applyInboxRoomSplit creates the conversation, forwards the context and
// re-binds an existing task so its card continues in the new room. The source
// conversation only receives the link, never a duplicated transcript.
func (s *Server) applyInboxRoomSplit(ctx context.Context, q db.InboxRequest, content string) string {
	cleanText, action, err := parseInboxRoomSplit(content)
	if err != nil {
		return err.Error()
	}
	if action == nil {
		return content
	}
	if s.projectStudioRepo == nil {
		return cleanText + "\n\n⚠️ Percakapan belum dapat dipisahkan: penyimpanan percakapan tidak tersedia."
	}
	source, err := s.projectStudioRepo.GetRoomByID(ctx, q.RoomID)
	if err != nil || source == nil {
		return cleanText + "\n\n⚠️ Percakapan asal tidak ditemukan; topik belum dipisahkan."
	}

	var detail *task.TaskDetailResponse
	if action.TaskID != "" {
		if s.taskSvc == nil {
			return cleanText + "\n\n⚠️ Pekerjaan belum dapat dipindahkan: layanan task tidak tersedia."
		}
		detail, err = s.taskSvc.GetTaskDetail(ctx, action.TaskID)
		if err != nil || detail == nil {
			return cleanText + fmt.Sprintf("\n\n⚠️ Pekerjaan `%s` tidak ditemukan; topik belum dipisahkan.", action.TaskID)
		}
	}
	projectID, projectOK := roomSplitProject(detail, source.ProjectID)
	if !projectOK {
		return cleanText + "\n\n⚠️ Pekerjaan itu berada di proyek lain; topik belum dipisahkan agar batas proyek tetap utuh."
	}

	agentID := roomAgentID(source.Topic)
	if agentID == "" {
		agentID = strings.TrimSpace(q.AgentID)
	}
	if agentID == "" {
		agentID = "agent_cuan"
	}

	roomID := ""
	if strings.TrimSpace(q.RequestID) != "" {
		roomID = db.GenerateDeterministicUUID("inbox-room-split", q.RequestID)
	}
	if roomID == "" {
		roomID = db.GenerateUUID()
	}
	room := &db.ProjectRoom{ID: roomID, ProjectID: projectID, Title: action.Title, Topic: "agent-topic:" + agentID}
	if err := s.projectStudioRepo.CreateRoom(ctx, room); err != nil {
		if !errors.Is(err, db.ErrDuplicateRoom) {
			return cleanText + fmt.Sprintf("\n\n⚠️ Gagal membuat percakapan baru: %v", err)
		}
		existing, getErr := s.projectStudioRepo.GetRoomByID(ctx, roomID)
		if getErr != nil || existing == nil {
			return cleanText + fmt.Sprintf("\n\n⚠️ Gagal membuat percakapan baru: %v", err)
		}
		room = existing
	}

	// Only seed the forwarded context once so a retried turn cannot duplicate it.
	if messages, listErr := s.projectStudioRepo.ListMessagesByRoomID(ctx, room.ID); listErr == nil && len(messages) == 0 {
		msg := &db.ProjectMessage{
			RoomID:     room.ID,
			AuthorType: "system",
			AuthorID:   "cuan_room_split",
			AuthorName: "Cuan",
			Content:    inboxRoomSplitSeed(source, action, detail),
		}
		if createErr := s.projectStudioRepo.CreateMessage(ctx, msg); createErr != nil {
			return cleanText + fmt.Sprintf("\n\n⚠️ Percakapan baru dibuat tetapi konteks gagal diteruskan: %v\n\n[Buka percakapan baru](/inbox/%s)", createErr, room.ID)
		}
	}

	workStays := ""
	if detail != nil {
		// Work that has already started is bound to the authorization, attempts
		// and verification provenance of its original conversation. Moving its
		// source room would silently detach that provenance, so the topic is
		// forwarded while the live work keeps its original authorization.
		if len(detail.Attempts) > 0 || (detail.Launch != nil && detail.Launch.State == "started") {
			workStays = fmt.Sprintf("\n\nPekerjaan [%s](/tasks/%s) sudah berjalan dan tetap terhubung ke percakapan asal agar riwayat verifikasinya utuh. Lanjutkan topik baru di percakapan ini; pekerjaan yang sedang berjalan tidak dipindahkan.", detail.Title, detail.ID)
		} else {
			// A pending launch still targets the source room. Stop it so the first
			// execution happens in this conversation under a fresh authorization.
			_, _ = s.taskSvc.CancelLaunches(ctx, detail.ID, time.Now().UTC())
			if _, updateErr := s.taskSvc.UpdateTask(ctx, detail.ID, "coordinator", task.UpdateTaskRequest{SourceRoomID: &room.ID}); updateErr != nil {
				return cleanText + fmt.Sprintf("\n\n⚠️ Percakapan baru dibuat tetapi pekerjaan gagal dipindahkan: %v\n\n[Buka percakapan baru](/inbox/%s)", updateErr, room.ID)
			}
		}
	}

	s.publishInbox(room.ID)
	if q.RoomID != "" && q.RoomID != room.ID {
		s.publishInbox(q.RoomID)
	}
	return cleanText + fmt.Sprintf("\n\n✓ Topik dipisahkan ke percakapan baru: [%s](/inbox/%s)", action.Title, room.ID) + workStays
}
