package server

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/project"
)

const (
	storageAlertRoomTopic = "agent-topic:system:storage"
	storageAlertRoomTitle = "Peringatan Kapasitas Server"

	// Alerts fire above this usage and clear below it: the gap is hysteresis so
	// a value hovering at the threshold cannot flap the conversation open and
	// closed every cycle.
	storageAlertFirePercent  = 80.0
	storageAlertClearPercent = 75.0

	storageAlertCooldown = 6 * time.Hour
	// Cluster-wide lease key: the cooldown must be decided from persisted room
	// state, not process memory, because the server and the chat worker both run
	// this cycle. Process-local state alone posted two identical cards 12s apart.
	storageAlertClusterLockKey = "cuan:storage-alert"
)

func isStorageAlertRoom(r db.ProjectRoom) bool {
	return r.Topic == storageAlertRoomTopic || r.Title == storageAlertRoomTitle
}

func isStorageRecoveryMessage(content string) bool {
	return strings.Contains(content, "Kapasitas penyimpanan server kembali normal")
}

func (s *Server) checkProactiveStorageAlert(ctx context.Context, telemetry ServerTelemetry) {
	if s.projectStudioRepo == nil {
		return
	}

	// A recovered host closes the alert conversation. Without this the room
	// stayed open forever, so the inbox could never be "all done" even after the
	// disk was reclaimed.
	if telemetry.DiskUsedPercent > 0 && telemetry.DiskUsedPercent <= storageAlertClearPercent && !telemetry.DiskWarning {
		s.resolveStorageAlertRooms(ctx, telemetry)
		return
	}
	if telemetry.DiskUsedPercent <= storageAlertFirePercent && !telemetry.DiskWarning {
		return
	}

	watchdogAlertMu.Lock()
	seenRecently := !lastStorageAlertTime.IsZero() && time.Since(lastStorageAlertTime) < storageAlertCooldown
	watchdogAlertMu.Unlock()
	if seenRecently {
		return
	}

	release, ok := s.acquireWatchdogLease(ctx, storageAlertClusterLockKey)
	if !ok {
		return
	}
	defer release()

	// 1. Search for an existing unresolved system storage alert room
	var targetRoomID string
	// An alert about the installation belongs to the Ops project. Inheriting a
	// development project from an existing room would re-bind host work to that
	// repository's lane and progress.
	projID := project.ProjectIDOps

	rooms, err := s.projectStudioRepo.ListAllRooms(ctx)
	if err == nil {
		for _, r := range rooms {
			if r.ResolvedAt != nil || s.isCustomerRoom(ctx, r.ID) {
				continue
			}
			if isStorageAlertRoom(r) {
				targetRoomID = r.ID
				break
			}
		}
	}

	// The cooldown is the durable check: the newest card in the room must be
	// older than it before another one is posted.
	if targetRoomID != "" {
		if messages, msgErr := s.projectStudioRepo.ListRecentMessagesByRoomID(ctx, targetRoomID, 1); msgErr == nil && len(messages) > 0 {
			last := messages[len(messages)-1]
			if last.AuthorID == "agent_cuan" && !isStorageRecoveryMessage(last.Content) && time.Since(last.CreatedAt) < storageAlertCooldown {
				watchdogAlertMu.Lock()
				lastStorageAlertTime = last.CreatedAt
				watchdogAlertMu.Unlock()
				return
			}
		}
	}

	// 2. If no existing dedicated room found, create a new room specifically for storage alerts
	if targetRoomID == "" {
		now := time.Now().UTC()
		targetRoomID = db.GenerateUUID()
		newRoom := &db.ProjectRoom{
			ID:        targetRoomID,
			ProjectID: projID,
			Title:     storageAlertRoomTitle,
			Topic:     storageAlertRoomTopic,
			CreatedAt: now,
			UpdatedAt: now,
		}
		if err := s.projectStudioRepo.CreateRoom(ctx, newRoom); err != nil {
			log.Printf("[Watchdog] Failed to create storage alert room: %v", err)
			return
		}
	}

	// Reclaiming host cache is operational work on the whole installation, not a
	// change to whichever repository happened to own the alert room. Binding the
	// card to that room's project made host maintenance inherit a development
	// project's lane, checkout and progress, so cleanup competed with unrelated
	// feature work. Host work belongs to the dedicated Ops project, which exists
	// only for installation-level operations and is separate from Default (the
	// owner's general work).
	hostProject := project.ProjectIDOps
	cleanupScope := "Menjalankan pembersihan aman terhadap artefak sementara dan cache build lama yang dapat ditulis oleh sesi saat ini (pertahankan cache Go/npm/Composer terbaru agar build berikutnya tidak cold-compile), lalu laporkan sisa ruang disk. Area milik root seperti /var/log cukup dicatat ukurannya bila tidak dapat ditulis tanpa menyebabkan task blocked."
	if telemetry.DiskUsedPercent >= 90 {
		cleanupScope = "Menjalankan pembersihan darurat terhadap artefak sementara dan cache build compiler yang dapat ditulis oleh sesi saat ini, lalu laporkan sisa ruang disk. Area milik root seperti /var/log cukup dicatat ukurannya bila tidak dapat ditulis tanpa menyebabkan task blocked."
	}
	alertMsg := fmt.Sprintf("Halo, kapasitas penyimpanan server mulai menipis (penggunaan ruang disk mencapai %.1f%%, tersisa %s). Agar sistem tetap berjalan optimal dan terhindar dari kendala layanan, disarankan untuk menjalankan pembersihan berkala terhadap file cache dan arsip sementara.\n\n```cuan-approval\n{\"title\":\"Optimasi & Pembersihan Ruang Penyimpanan\",\"description\":\"%s\",\"project_id\":\"%s\",\"execution_category\":\"ops\",\"required_stages\":[]}\n```",
		telemetry.DiskUsedPercent, formatBytes(telemetry.DiskFreeBytes), cleanupScope, hostProject)

	msg := &db.ProjectMessage{
		ID:         db.GenerateUUID(),
		RoomID:     targetRoomID,
		AuthorType: "agent",
		AuthorID:   "agent_cuan",
		AuthorName: "Cuan Watchdog",
		Content:    alertMsg,
		CreatedAt:  time.Now().UTC(),
		UpdatedAt:  time.Now().UTC(),
	}
	if err := s.projectStudioRepo.CreateMessage(ctx, msg); err == nil {
		watchdogAlertMu.Lock()
		lastStorageAlertTime = time.Now().UTC()
		watchdogAlertMu.Unlock()
		log.Printf("[Watchdog] Proactive proposal card posted to room %s for disk pressure %.1f%%", targetRoomID, telemetry.DiskUsedPercent)
		s.publishInbox(targetRoomID)
	}
}

// resolveStorageAlertRooms closes open storage alert conversations once the
// disk is back below the clear threshold. It only closes rooms whose newest
// message is still the watchdog alert: an owner reply or follow-up work in the
// room means the conversation belongs to someone else now.
func (s *Server) resolveStorageAlertRooms(ctx context.Context, telemetry ServerTelemetry) {
	release, ok := s.acquireWatchdogLease(ctx, storageAlertClusterLockKey)
	if !ok {
		return
	}
	defer release()

	rooms, err := s.projectStudioRepo.ListAllRooms(ctx)
	if err != nil {
		return
	}
	for _, r := range rooms {
		if r.ResolvedAt != nil || !isStorageAlertRoom(r) || s.isCustomerRoom(ctx, r.ID) {
			continue
		}
		messages, msgErr := s.projectStudioRepo.ListRecentMessagesByRoomID(ctx, r.ID, 1)
		if msgErr != nil || len(messages) == 0 {
			continue
		}
		last := messages[len(messages)-1]
		if last.AuthorID != "agent_cuan" || isStorageRecoveryMessage(last.Content) {
			continue
		}
		recovery := fmt.Sprintf("Kapasitas penyimpanan server kembali normal (penggunaan ruang disk %.1f%%, tersisa %s).", telemetry.DiskUsedPercent, formatBytes(telemetry.DiskFreeBytes))
		recoveryMsg := &db.ProjectMessage{
			ID:         db.GenerateUUID(),
			RoomID:     r.ID,
			AuthorType: "agent",
			AuthorID:   "agent_cuan",
			AuthorName: "Cuan Watchdog",
			Content:    recovery,
			CreatedAt:  time.Now().UTC(),
			UpdatedAt:  time.Now().UTC(),
		}
		if err := s.projectStudioRepo.CreateMessage(ctx, recoveryMsg); err != nil {
			continue
		}
		now := time.Now().UTC()
		if err := s.projectStudioRepo.SetRoomResolved(ctx, r.ID, &now); err == nil {
			watchdogAlertMu.Lock()
			lastStorageAlertTime = time.Time{}
			watchdogAlertMu.Unlock()
			s.publishInbox(r.ID)
		}
	}
}

