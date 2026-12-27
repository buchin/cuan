package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/git"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

const (
	platformBugRoomTopic       = "agent-topic:system:platform-bugs"
	platformBugRoomTitle       = "Diagnostik Internal Cuan"
	platformBugClusterLockKey  = "cuan:platform-bug-watchdog"
	platformBugCheckInterval   = 2 * time.Minute
	platformBugCooldown        = 24 * time.Hour
	platformBugMarkerPrefix   = "Kode deteksi: `"
	platformBugMarkerSuffix   = "`"
)

type platformBugSignal struct {
	Signature   string
	Title       string
	Summary     string
	RCAGuidance string
}

func isPlatformBugRoom(r db.ProjectRoom) bool {
	return r.Topic == platformBugRoomTopic || r.Title == platformBugRoomTitle
}

func platformBugMarker(sig string) string {
	return platformBugMarkerPrefix + sig + platformBugMarkerSuffix
}

func isReservedSystemProjectName(name string) bool {
	if isOpsProjectName(name) {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(name), project.ProjectIDDefault)
}

func (s *Server) resolveCuanSourceProject(ctx context.Context) *project.ProjectResponse {
	if s == nil || s.projectSvc == nil {
		return nil
	}
	projects, err := s.projectSvc.List(ctx)
	if err != nil {
		return nil
	}
	wantRepo := ""
	if s.cfg != nil {
		wantRepo = strings.TrimSpace(s.cfg.SourceRepository)
	}
	if wantRepo != "" {
		for _, p := range projects {
			if p == nil || p.IsArchived || project.IsSystemProjectID(p.ID) || strings.TrimSpace(p.RepoURL) == "" {
				continue
			}
			if owner, name, err := git.ParseGitHubURL(p.RepoURL); err == nil {
				if strings.EqualFold(owner+"/"+name, wantRepo) {
					return p
				}
			}
		}
	}
	for _, p := range projects {
		if p == nil || p.IsArchived || project.IsSystemProjectID(p.ID) || strings.TrimSpace(p.RepoURL) == "" {
			continue
		}
		if isCuanProject(p) {
			return p
		}
	}
	return nil
}

func (s *Server) detectPlatformBugSignals(ctx context.Context, selfRoomIDs map[string]bool) []platformBugSignal {
	var signals []platformBugSignal
	seen := make(map[string]bool)
	add := func(sig platformBugSignal) {
		if sig.Signature == "" || seen[sig.Signature] {
			return
		}
		seen[sig.Signature] = true
		signals = append(signals, sig)
	}

	if s.projectSvc != nil {
		if projects, err := s.projectSvc.List(ctx); err == nil {
			for _, p := range projects {
				if p == nil || p.IsArchived || project.IsSystemProjectID(p.ID) {
					continue
				}
				if strings.TrimSpace(p.RepoURL) != "" {
					continue
				}
				if !isReservedSystemProjectName(p.Name) {
					continue
				}
				key := strings.ToLower(strings.TrimSpace(p.Name))
				add(platformBugSignal{
					Signature: "reserved-project-materialized:" + key,
					Title:     fmt.Sprintf("RCA: Project kosong %q terbuat otomatis", p.Name),
					Summary: fmt.Sprintf(
						"Terdeteksi project kosong aktif `%s` (`%s`) tanpa repository yang memakai nama sistem `%s`.",
						p.Name, p.ID, key,
					),
					RCAGuidance: fmt.Sprintf(
						"Audit baca-saja di repo Cuan untuk melacak bagaimana project kosong `%s` (ID `%s`, nama `%s`) terbuat atau terikat. Periksa resolusi `project_id`/`project_name` di `internal/server/inbox_delegation.go`, `internal/server/inbox_project.go`, dan `internal/server/inbox_context.go`. Jangan ubah file, jangan hapus project, jangan push/deploy. Laporkan akar masalah dan rencana patch minimal + tes regresi.",
						p.Name, p.ID, key,
					),
				})
			}
		}
	}

	if s.taskSvc != nil && s.taskSvc.Store() != nil {
		if blocked, err := s.taskSvc.ListTasks(ctx, task.TaskFilter{Status: task.TaskStatusBlocked}); err == nil {
			for _, t := range blocked {
				if t == nil || selfRoomIDs[t.SourceRoomID] {
					continue
				}
				activities, actErr := s.taskSvc.Store().ListActivities(ctx, t.ID)
				if actErr != nil {
					continue
				}
				for _, a := range activities {
					if a == nil || a.ActivityType != task.ActivityPlatformBoundaryDenied {
						continue
					}
					ev, ok := task.ParsePlatformBoundaryEvent(a.Message)
					if !ok || ev.Code != task.BoundaryCodeOwnerDenied {
						continue
					}
					toolLabel := ev.Tool
					if toolLabel == "" {
						toolLabel = "owner_tool"
					}
					add(platformBugSignal{
						Signature: "owner-boundary-denied:" + t.ID + ":" + toolLabel,
						Title:     "RCA: Task terhambat batas akses Owner",
						Summary: fmt.Sprintf(
							"Task `%s` (%s) statusnya `blocked` setelah tool `%s` ditolak dengan kode terstruktur `%s`.",
							t.ID, t.Title, toolLabel, ev.Code,
						),
						RCAGuidance: fmt.Sprintf(
							"Audit baca-saja di repo Cuan untuk task `%s` (room `%s`, project `%s`). Sesi task mencatat event terstruktur `%s` saat memanggil `%s`. Lacak mengapa instruksi/konteks project mengarahkan sesi ke tool Owner itu atau apakah task terikat ke project yang salah. Jangan melonggarkan boundary keamanan `boundTaskSession`, jangan ubah file, dan jangan push/deploy. Laporkan RCA dan rencana patch minimal + tes regresi.",
							t.ID, t.SourceRoomID, t.ProjectID, ev.Code, toolLabel,
						),
					})
					break
				}
			}
		}
	}

	return signals
}

func (s *Server) checkPlatformBugWatchdog(ctx context.Context) {
	if s == nil || s.projectStudioRepo == nil || s.projectSvc == nil {
		return
	}

	watchdogAlertMu.Lock()
	due := lastPlatformBugCheck.IsZero() || time.Since(lastPlatformBugCheck) >= platformBugCheckInterval
	if due {
		lastPlatformBugCheck = time.Now().UTC()
	}
	watchdogAlertMu.Unlock()
	if !due {
		return
	}

	cuanProj := s.resolveCuanSourceProject(ctx)
	if cuanProj == nil {
		return
	}

	rooms, err := s.projectStudioRepo.ListAllRooms(ctx)
	if err != nil {
		return
	}
	selfRoomIDs := make(map[string]bool)
	var targetRoomID string
	for _, r := range rooms {
		if s.isCustomerRoom(ctx, r.ID) || !isPlatformBugRoom(r) {
			continue
		}
		selfRoomIDs[r.ID] = true
		if r.ResolvedAt == nil && targetRoomID == "" {
			targetRoomID = r.ID
		}
	}

	signals := s.detectPlatformBugSignals(ctx, selfRoomIDs)
	if len(signals) == 0 {
		return
	}

	release, ok := s.acquireWatchdogLease(ctx, platformBugClusterLockKey)
	if !ok {
		return
	}
	defer release()

	// Re-check recent messages across all platform-bug rooms for durable dedup.
	recentlyReported := make(map[string]bool)
	cutoff := time.Now().UTC().Add(-platformBugCooldown)
	for roomID := range selfRoomIDs {
		msgs, msgErr := s.projectStudioRepo.ListRecentMessagesByRoomID(ctx, roomID, 50)
		if msgErr != nil {
			continue
		}
		for _, m := range msgs {
			if m.CreatedAt.Before(cutoff) {
				continue
			}
			for _, sig := range signals {
				if strings.Contains(m.Content, platformBugMarker(sig.Signature)) {
					recentlyReported[sig.Signature] = true
				}
			}
		}
	}

	var pending []platformBugSignal
	for _, sig := range signals {
		if !recentlyReported[sig.Signature] {
			pending = append(pending, sig)
		}
	}
	if len(pending) == 0 {
		return
	}

	if targetRoomID == "" {
		now := time.Now().UTC()
		targetRoomID = db.GenerateUUID()
		room := &db.ProjectRoom{
			ID:        targetRoomID,
			ProjectID: cuanProj.ID,
			Title:     platformBugRoomTitle,
			Topic:     platformBugRoomTopic,
			CreatedAt: now,
			UpdatedAt: now,
		}
		if err := s.projectStudioRepo.CreateRoom(ctx, room); err != nil {
			log.Printf("[Watchdog] Failed to create platform bug room: %v", err)
			return
		}
	}

	allowFalse := false
	readOnlyTrue := true
	for _, sig := range pending {
		plan := inboxApprovalPlan{
			Title:              truncateRunes(sig.Title, 200),
			Description:        truncateRunes(sig.RCAGuidance, 6000),
			ProjectID:          cuanProj.ID,
			ExecutionCategory:  task.ExecutionCategoryReadOnly,
			RequiredStages:     []string{},
			AllowPush:          &allowFalse,
			AllowDeploy:        &allowFalse,
			ReadOnlyRepository: &readOnlyTrue,
			ApproveLabel:       "Mulai Diagnosis",
			ActionNote:         "Menjalankan audit baca-saja di repo Cuan untuk menyusun RCA dan rencana patch minimal.",
		}
		rawPlan, marshalErr := json.Marshal(plan)
		if marshalErr != nil {
			continue
		}
		content := fmt.Sprintf(
			"Watchdog mendeteksi indikasi bug internal di platform Cuan:\n\n%s\n\n%s\n\nKalau disetujui, Cuan akan menjalankan diagnosis baca-saja dulu (tanpa ubah kode, push, atau deploy) dan menyiapkan rencana patch minimal untuk ditinjau.\n\n```cuan-approval\n%s\n```",
			sig.Summary,
			platformBugMarker(sig.Signature),
			string(rawPlan),
		)
		now := time.Now().UTC()
		msg := &db.ProjectMessage{
			ID:         db.GenerateUUID(),
			RoomID:     targetRoomID,
			AuthorType: "agent",
			AuthorID:   "agent_cuan",
			AuthorName: "Cuan Watchdog",
			Content:    content,
			CreatedAt:  now,
			UpdatedAt:  now,
		}
		if err := s.projectStudioRepo.CreateMessage(ctx, msg); err != nil {
			log.Printf("[Watchdog] Failed to post platform bug proposal (%s): %v", sig.Signature, err)
			continue
		}
		log.Printf("[Watchdog] Platform bug diagnosis proposal posted to room %s (%s)", targetRoomID, sig.Signature)
		s.publishInbox(targetRoomID)
	}
}
