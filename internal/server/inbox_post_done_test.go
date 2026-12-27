package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

func TestWatchdogSkipsActiveOrQueuedInboxWorkReview(t *testing.T) {
	for _, state := range []string{"queued", "running"} {
		t.Run(state, func(t *testing.T) {
			ctx := context.Background()
			taskStore := task.NewMemoryStore()
			taskSvc := task.NewService(taskStore, nil)
			repo := db.NewMemoryProjectStudioRepository()

			room := &db.ProjectRoom{ID: db.GenerateUUID(), ProjectID: "proj_test", Title: "Customer Room", Topic: "customer:visitor-1"}
			if err := repo.CreateRoom(ctx, room); err != nil {
				t.Fatal(err)
			}

			now := time.Now().UTC()
			item := &task.Task{
				ID:                "task_review_race_" + state,
				ProjectID:         "proj_test",
				SourceRoomID:      room.ID,
				Title:             "Audit endpoint login pelanggan",
				Status:            task.TaskStatusReview,
				ExecutionCategory: task.ExecutionCategoryReadOnly,
				Summary:           "Audit berhasil dijalankan dan semua endpoint normal.",
				CompleteNote:      "Verifikasi independen PASS 100%.",
				DoDChecklist:      []task.DoDItem{{ID: "dod_1", Text: "Cek endpoint", Completed: true}},
				CreatedAt:         now,
				UpdatedAt:         now,
			}
			if err := taskStore.CreateTask(ctx, item); err != nil {
				t.Fatal(err)
			}
			zero := 0
			if err := taskStore.CreateAttempt(ctx, &task.TaskAttempt{
				ID:        "att_race_" + state,
				TaskID:    item.ID,
				Status:    task.AttemptStatusSucceeded,
				ExitCode:  &zero,
				CreatedAt: now,
			}); err != nil {
				t.Fatal(err)
			}

			reqID := delegationMessageID("task-review:att_race_" + state)
			msgID := delegationMessageID("task-review:att_race_" + state + ":input")
			replyID := delegationMessageID("task-review:att_race_" + state + ":reply")
			q := db.InboxRequest{
				OwnerID:     "operator_user",
				AgentID:     db.AgentIDCuan,
				RoomID:      room.ID,
				RequestID:   reqID,
				MessageID:   msgID,
				ReplyID:     replyID,
				PayloadHash: reqID,
				State:       state,
				CreatedAt:   now,
				Deadline:    now.Add(10 * time.Minute),
			}
			msg := &db.ProjectMessage{
				ID:         msgID,
				RoomID:     room.ID,
				AuthorType: "system",
				AuthorID:   "cuan_work_review",
				AuthorName: "Cuan",
				Content:    "Review the result for [Audit](/tasks/" + item.ID + ").",
				CreatedAt:  now,
				UpdatedAt:  now,
			}
			if _, _, err := repo.AcceptInboxRequest(ctx, q, msg); err != nil {
				t.Fatal(err)
			}

			srv := &Server{taskSvc: taskSvc, projectStudioRepo: repo}
			srv.reconcileVerifiedPublicationTasks(ctx)

			got, err := taskStore.GetTask(ctx, item.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.Status != task.TaskStatusReview {
				t.Fatalf("watchdog preempted %s cuan_work_review; status became %q", state, got.Status)
			}
		})
	}
}

func installPostDoneMockCLI(t *testing.T, scriptBody string) {
	t.Helper()
	bin := strings.Split(os.Getenv("PATH"), ":")[0]
	binary := filepath.Join(bin, "agy")
	orig, _ := os.ReadFile(binary)
	t.Cleanup(func() {
		if len(orig) > 0 {
			_ = os.WriteFile(binary, orig, 0700)
		}
	})
	if err := os.WriteFile(binary, []byte(scriptBody), 0700); err != nil {
		t.Fatal(err)
	}
}

func TestPostDoneHook_CustomerRoomEmitsCustomerReply(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	ctx := context.Background()
	s.inboxStopping.Store(false)
	s.wireTaskService(s.taskSvc)

	payloadJSON, _ := json.Marshal(map[string]any{
		"reply":       "Audit login pelanggan sudah selesai diverifikasi. Draf balasan siap ditinjau.",
		"topic_title": "",
		"action": map[string]any{
			"kind": "customer_reply",
			"payload": map[string]string{
				"draft": "Halo kak, kendala login sudah kami periksa dan layanan saat ini normal kembali. Silakan dicoba login ulang ya kak.",
			},
		},
	})
	cliOut, _ := json.Marshal(map[string]any{
		"event":  "result",
		"result": map[string]string{"status": "SUCCESS", "response": string(payloadJSON)},
	})
	installPostDoneMockCLI(t, "#!/bin/sh\nprintf '%s\\n' '"+strings.ReplaceAll(string(cliOut), "'", "'\\''")+"'\n")

	roomID := db.GenerateUUID()
	visitorMsgID := db.GenerateUUID()
	now := time.Now().UTC()
	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{
		ID:        roomID,
		ProjectID: "default",
		Title:     "Visitor Support",
		Topic:     "customer:visitor-123",
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.projectStudioRepo.CreateMessage(ctx, &db.ProjectMessage{
		ID:         visitorMsgID,
		RoomID:     roomID,
		AuthorType: "user",
		AuthorID:   "visitor_123",
		AuthorName: "Visitor",
		Content:    "Kak, kok saya tidak bisa login ya?",
		CreatedAt:  now.Add(-time.Minute),
	}); err != nil {
		t.Fatal(err)
	}

	created, err := s.taskSvc.CreateTask(ctx, "operator_user", task.CreateTaskRequest{
		Title:             "Cek kendala login pengunjung",
		Instructions:      "Periksa status layanan login.",
		Status:            task.TaskStatusBacklog,
		ProjectID:         "default",
		SourceRoomID:      roomID,
		SourceMessageID:   visitorMsgID,
		AssignedAgent:     "agent_lifecycle",
		ExecutionCategory: task.ExecutionCategoryReadOnly,
	})
	if err != nil {
		t.Fatal(err)
	}
	reviewStatus := task.TaskStatusReview
	summary := "Layanan autentikasi berjalan normal, tidak ada error 500."
	completeNote := "Pengecekan endpoint login sukses."
	if _, err := s.taskSvc.UpdateTask(ctx, created.ID, "runner", task.UpdateTaskRequest{
		Status:       &reviewStatus,
		Summary:      &summary,
		CompleteNote: &completeNote,
	}); err != nil {
		t.Fatal(err)
	}
	zero := 0
	if _, err := s.taskSvc.CreateAttempt(ctx, created.ID, "operator_user", task.CreateAttemptRequest{
		RunnerID: "runner-1", AgentName: "agent_lifecycle", RequestID: db.GenerateUUID(),
	}); err != nil {
		t.Fatal(err)
	}
	detail, _ := s.taskSvc.GetTaskDetail(ctx, created.ID)
	detail.LatestAttempt.Status = task.AttemptStatusSucceeded
	detail.LatestAttempt.ExitCode = &zero
	_ = s.taskSvc.Store().UpdateAttempt(ctx, detail.LatestAttempt)

	// Mark done externally (e.g. scrum_master watchdog or CLI) without taskReviewCompletionKey
	done := task.TaskStatusDone
	updated, err := s.taskSvc.UpdateTask(ctx, created.ID, "scrum_master", task.UpdateTaskRequest{Status: &done})
	if err != nil {
		t.Fatal(err)
	}

	// Deterministic PostTaskCompletionMessage must NOT preempt the queued post-done hook
	if err := s.PostTaskCompletionMessage(ctx, updated); err != nil {
		t.Fatal(err)
	}
	// Duplicate queue call must be idempotent
	if !s.queuePostDoneCoordinatorHook(ctx, updated) {
		t.Fatal("expected idempotent post-done hook ownership")
	}

	reqs, err := s.projectStudioRepo.(db.InboxRequestRepository).ListInboxRequests(ctx, roomID)
	if err != nil {
		t.Fatal(err)
	}
	if len(reqs) != 1 || reqs[0].State != "queued" {
		t.Fatalf("expected 1 queued cuan_post_done request, got %+v", reqs)
	}

	// Drain the room so the coordinator post-done hook executes
	s.drainInboxRoom(roomID)

	msgs, err := s.projectStudioRepo.ListMessagesByRoomID(ctx, roomID)
	if err != nil {
		t.Fatal(err)
	}
	visible := visibleInboxMessages(msgs)
	if len(visible) != 2 {
		t.Fatalf("expected 2 visible messages (visitor + 1 agent reply), got %d: %+v", len(visible), visible)
	}
	agentReply := visible[1]
	if !strings.Contains(agentReply.Content, "/tasks/"+created.ID) {
		t.Fatalf("expected task link in closing reply, got %q", agentReply.Content)
	}
	draft := extractCustomerReplyDraft(agentReply.Content)
	if !strings.Contains(draft, "kendala login sudah kami periksa") || strings.Contains(draft, "/tasks/") {
		t.Fatalf("unexpected customer reply draft: %q (full=%q)", draft, agentReply.Content)
	}

	// Ensure Room resolution ignores internal cuan_post_done system message
	future := visible[1].CreatedAt
	if err := s.projectStudioRepo.SetRoomResolved(ctx, roomID, &future); err != nil {
		t.Fatalf("SetRoomResolved should ignore cuan_post_done system message: %v", err)
	}
}

func TestPostDoneHook_ApprovalAndNullAndNonCustomerGuard(t *testing.T) {
	t.Run("approval_proposal", func(t *testing.T) {
		s, _, _, _ := inboxFixture(t)
		ctx := context.Background()
		s.inboxStopping.Store(false)
		s.wireTaskService(s.taskSvc)

		payloadJSON, _ := json.Marshal(map[string]any{
			"reply":       "Audit MCP selesai dan ditemukan 2 celah konfigurasi. Siap dilanjutkan jika disetujui.",
			"topic_title": "",
			"action": map[string]any{
				"kind": "approval",
				"payload": map[string]any{
					"title":              "Perbaiki 2 celah konfigurasi MCP",
					"description":        "Perbaiki transport config sesuai hasil audit.",
					"project_id":         "default",
					"execution_category": "code",
				},
			},
		})
		cliOut, _ := json.Marshal(map[string]any{
			"event":  "result",
			"result": map[string]string{"status": "SUCCESS", "response": string(payloadJSON)},
		})
		installPostDoneMockCLI(t, "#!/bin/sh\nprintf '%s\\n' '"+strings.ReplaceAll(string(cliOut), "'", "'\\''")+"'\n")

		roomID := db.GenerateUUID()
		_ = s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: roomID, ProjectID: "default", Title: "Owner Room", Topic: "agent:agent_lifecycle"})
		created, err := s.taskSvc.CreateTask(ctx, "operator_user", task.CreateTaskRequest{
			Title: "Audit MCP", Instructions: "Audit config", Status: task.TaskStatusBacklog,
			ProjectID: "default", SourceRoomID: roomID, AssignedAgent: "agent_lifecycle",
		})
		if err != nil {
			t.Fatal(err)
		}
		review := task.TaskStatusReview
		summary := "Audit MCP selesai dan ditemukan 2 celah konfigurasi."
		completeNote := "Hasil audit MCP terverifikasi."
		if _, err := s.taskSvc.UpdateTask(ctx, created.ID, "runner", task.UpdateTaskRequest{
			Status: &review, Summary: &summary, CompleteNote: &completeNote,
		}); err != nil {
			t.Fatal(err)
		}
		done := task.TaskStatusDone
		if _, err := s.taskSvc.UpdateTask(ctx, created.ID, "scrum_master", task.UpdateTaskRequest{Status: &done}); err != nil {
			t.Fatal(err)
		}
		s.drainInboxRoom(roomID)

		visible := visibleInboxMessages(mustListRoomMessages(t, s.projectStudioRepo, roomID))
		if len(visible) != 1 {
			t.Fatalf("expected 1 visible closing message, got %d", len(visible))
		}
		if plan := parseInboxApprovalPlan(visible[0].Content); plan == nil || plan.Title != "Perbaiki 2 celah konfigurasi MCP" {
			t.Fatalf("expected approval proposal card, got %q", visible[0].Content)
		}
	})

	t.Run("non_customer_strips_customer_reply_and_allows_null", func(t *testing.T) {
		s, _, _, _ := inboxFixture(t)
		ctx := context.Background()
		s.inboxStopping.Store(false)
		s.wireTaskService(s.taskSvc)

		payloadJSON, _ := json.Marshal(map[string]any{
			"reply":       "Pengecekan status selesai: layanan aktif normal.",
			"topic_title": "",
			"action": map[string]any{
				"kind":    "customer_reply",
				"payload": map[string]string{"draft": "Should be stripped in non-customer room"},
			},
		})
		cliOut, _ := json.Marshal(map[string]any{
			"event":  "result",
			"result": map[string]string{"status": "SUCCESS", "response": string(payloadJSON)},
		})
		installPostDoneMockCLI(t, "#!/bin/sh\nprintf '%s\\n' '"+strings.ReplaceAll(string(cliOut), "'", "'\\''")+"'\n")

		roomID := db.GenerateUUID()
		_ = s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: roomID, ProjectID: "default", Title: "Owner Room", Topic: "agent:agent_lifecycle"})
		created, err := s.taskSvc.CreateTask(ctx, "operator_user", task.CreateTaskRequest{
			Title: "Cek status", Instructions: "Cek status", Status: task.TaskStatusBacklog,
			ProjectID: "default", SourceRoomID: roomID, AssignedAgent: "agent_lifecycle",
		})
		if err != nil {
			t.Fatal(err)
		}
		review := task.TaskStatusReview
		summary := "Layanan aktif normal tanpa kendala."
		completeNote := "Status endpoint terverifikasi 200 OK."
		if _, err := s.taskSvc.UpdateTask(ctx, created.ID, "runner", task.UpdateTaskRequest{
			Status: &review, Summary: &summary, CompleteNote: &completeNote,
		}); err != nil {
			t.Fatal(err)
		}
		done := task.TaskStatusDone
		if _, err := s.taskSvc.UpdateTask(ctx, created.ID, "scrum_master", task.UpdateTaskRequest{Status: &done}); err != nil {
			t.Fatal(err)
		}
		s.drainInboxRoom(roomID)

		visible := visibleInboxMessages(mustListRoomMessages(t, s.projectStudioRepo, roomID))
		if len(visible) != 1 {
			t.Fatalf("expected 1 visible closing message, got %d", len(visible))
		}
		if extractCustomerReplyDraft(visible[0].Content) != "" {
			t.Fatalf("expected customer_reply stripped in non-customer room, got %q", visible[0].Content)
		}
		if !strings.Contains(visible[0].Content, "layanan aktif normal") {
			t.Fatalf("expected concise closing summary, got %q", visible[0].Content)
		}
	})

	t.Run("null_action_concise_closeout", func(t *testing.T) {
		s, _, _, _ := inboxFixture(t)
		ctx := context.Background()
		s.inboxStopping.Store(false)
		s.wireTaskService(s.taskSvc)

		payloadJSON, _ := json.Marshal(map[string]any{
			"reply":       "Pengecekan selesai, seluruh endpoint merespons 200 OK tanpa error.",
			"topic_title": "",
			"action":      nil,
		})
		cliOut, _ := json.Marshal(map[string]any{
			"event":  "result",
			"result": map[string]string{"status": "SUCCESS", "response": string(payloadJSON)},
		})
		installPostDoneMockCLI(t, "#!/bin/sh\nprintf '%s\\n' '"+strings.ReplaceAll(string(cliOut), "'", "'\\''")+"'\n")

		roomID := db.GenerateUUID()
		_ = s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: roomID, ProjectID: "default", Title: "Owner Room", Topic: "agent:agent_lifecycle"})
		created, err := s.taskSvc.CreateTask(ctx, "operator_user", task.CreateTaskRequest{
			Title: "Cek kesehatan API", Instructions: "Cek API", Status: task.TaskStatusBacklog,
			ProjectID: "default", SourceRoomID: roomID, AssignedAgent: "agent_lifecycle",
		})
		if err != nil {
			t.Fatal(err)
		}
		review := task.TaskStatusReview
		summary := "Semua endpoint sehat."
		completeNote := "Pengecekan HTTP 200 OK."
		if _, err := s.taskSvc.UpdateTask(ctx, created.ID, "runner", task.UpdateTaskRequest{
			Status: &review, Summary: &summary, CompleteNote: &completeNote,
		}); err != nil {
			t.Fatal(err)
		}
		done := task.TaskStatusDone
		if _, err := s.taskSvc.UpdateTask(ctx, created.ID, "scrum_master", task.UpdateTaskRequest{Status: &done}); err != nil {
			t.Fatal(err)
		}
		s.drainInboxRoom(roomID)

		visible := visibleInboxMessages(mustListRoomMessages(t, s.projectStudioRepo, roomID))
		if len(visible) != 1 {
			t.Fatalf("expected 1 visible closing message, got %d", len(visible))
		}
		if parseInboxApprovalPlan(visible[0].Content) != nil || extractCustomerReplyDraft(visible[0].Content) != "" {
			t.Fatalf("expected pure concise closeout without cards, got %q", visible[0].Content)
		}
		if !strings.Contains(visible[0].Content, "200 OK") {
			t.Fatalf("expected concise closeout text, got %q", visible[0].Content)
		}
	})
}

func TestPostDoneHook_DeliversApprovalAlreadyPresentInAcceptedTaskReport(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	ctx := context.Background()
	s.inboxStopping.Store(false)
	s.wireTaskService(s.taskSvc)

	payloadJSON, _ := json.Marshal(map[string]any{
		"reply":       "Draft approval siap ditinjau.",
		"topic_title": "",
		"action":      nil,
	})
	cliOut, _ := json.Marshal(map[string]any{
		"event":  "result",
		"result": map[string]string{"status": "SUCCESS", "response": string(payloadJSON)},
	})
	installPostDoneMockCLI(t, "#!/bin/sh\nprintf '%s\\n' '"+strings.ReplaceAll(string(cliOut), "'", "'\\''")+"'\n")

	roomID := db.GenerateUUID()
	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: roomID, ProjectID: "default", Title: "Owner Room", Topic: "agent:agent_lifecycle"}); err != nil {
		t.Fatal(err)
	}
	draft := "Saat repo privat ikut dalam proses deployment, checkout memakai akses milik proyek."
	plan := map[string]any{
		"execution_category": "ops",
		"title":              "Posting Daily Ship Log ke dev-null.sh",
		"description":        draft,
		"approve_label":      "Setuju & Posting",
		"action_note":        "Menyetujui akan langsung memposting draft di atas ke dev-null.sh.",
	}
	planJSON, _ := json.Marshal(plan)
	summary := "Berikut preview postingan.\n\n" + draft + "\n\n```cuan-approval\n" + string(planJSON) + "\n```"
	created, err := s.taskSvc.CreateTask(ctx, "operator_user", task.CreateTaskRequest{
		Title: "DevNull Daily Ship Log & Story Drafter", Instructions: "Siapkan approval preview; jangan posting.",
		Status: task.TaskStatusBacklog, ProjectID: "default", SourceRoomID: roomID, AssignedAgent: "agent_lifecycle",
	})
	if err != nil {
		t.Fatal(err)
	}
	review := task.TaskStatusReview
	completeNote := "Draf dan payload approval siap. Tidak ada posting eksternal."
	if _, err := s.taskSvc.UpdateTask(ctx, created.ID, "runner", task.UpdateTaskRequest{Status: &review, Summary: &summary, CompleteNote: &completeNote}); err != nil {
		t.Fatal(err)
	}
	done := task.TaskStatusDone
	if _, err := s.taskSvc.UpdateTask(ctx, created.ID, "coordinator", task.UpdateTaskRequest{Status: &done}); err != nil {
		t.Fatal(err)
	}
	s.drainInboxRoom(roomID)

	visible := visibleInboxMessages(mustListRoomMessages(t, s.projectStudioRepo, roomID))
	if len(visible) != 1 {
		t.Fatalf("expected one canonical completion delivery, got %d messages: %+v", len(visible), visible)
	}
	approval := parseInboxApprovalPlan(visible[0].Content)
	if approval == nil || approval.Title != "Posting Daily Ship Log ke dev-null.sh" || approval.ApproveLabel != "Setuju & Posting" || !strings.Contains(approval.Description, draft) {
		t.Fatalf("accepted report approval was not delivered when coordinator omitted its action: %q / %+v", visible[0].Content, approval)
	}
}

func TestPostDoneHook_SkipsWhenWorkReviewCompletedTask(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	ctx := context.Background()
	s.inboxStopping.Store(false)
	s.wireTaskService(s.taskSvc)

	roomID := db.GenerateUUID()
	_ = s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: roomID, ProjectID: "default", Title: "Review Room", Topic: "agent:agent_lifecycle"})
	created, err := s.taskSvc.CreateTask(ctx, "operator_user", task.CreateTaskRequest{
		Title: "Reviewed task", Instructions: "Check", Status: task.TaskStatusBacklog,
		ProjectID: "default", SourceRoomID: roomID, AssignedAgent: "agent_lifecycle",
	})
	if err != nil {
		t.Fatal(err)
	}
	review := task.TaskStatusReview
	summary := "Done."
	completeNote := "Verified."
	if _, err := s.taskSvc.UpdateTask(ctx, created.ID, "runner", task.UpdateTaskRequest{
		Status: &review, Summary: &summary, CompleteNote: &completeNote,
	}); err != nil {
		t.Fatal(err)
	}
	done := task.TaskStatusDone
	reviewCtx := context.WithValue(ctx, taskReviewCompletionKey{}, true)
	reviewCtx = context.WithValue(reviewCtx, taskReviewRoomIDKey{}, roomID)
	if _, err := s.taskSvc.UpdateTask(reviewCtx, created.ID, "coordinator", task.UpdateTaskRequest{Status: &done}); err != nil {
		t.Fatal(err)
	}

	reqs, err := s.projectStudioRepo.(db.InboxRequestRepository).ListInboxRequests(ctx, roomID)
	if err != nil {
		t.Fatal(err)
	}
	if len(reqs) != 0 {
		t.Fatalf("expected zero cuan_post_done requests when cuan_work_review completed task, got %+v", reqs)
	}
}

func TestPostDoneHook_FallbackOnProviderFailure(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	ctx := context.Background()
	s.inboxStopping.Store(false)
	s.wireTaskService(s.taskSvc)

	installPostDoneMockCLI(t, "#!/bin/sh\necho 'provider outage' >&2\nexit 1\n")

	roomID := db.GenerateUUID()
	_ = s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{
		ID: roomID, ProjectID: "default", Title: "Customer Outage Room", Topic: "customer:visitor-fail",
	})
	created, err := s.taskSvc.CreateTask(ctx, "operator_user", task.CreateTaskRequest{
		Title:         "Cek status layanan",
		Instructions:  "Cek apakah ada gangguan.",
		Status:        task.TaskStatusBacklog,
		ProjectID:     "default",
		SourceRoomID:  roomID,
		AssignedAgent: "agent_lifecycle",
	})
	if err != nil {
		t.Fatal(err)
	}
	reviewStatus := task.TaskStatusReview
	summary := "Gangguan berasal dari provider pembayaran."
	completeNote := "Hasil terverifikasi.\n\n**Customer reply draft:**\n> Halo kak, saat ini provider pembayaran sedang gangguan dan tim kami memantau pemulihannya."
	if _, err := s.taskSvc.UpdateTask(ctx, created.ID, "runner", task.UpdateTaskRequest{
		Status:       &reviewStatus,
		Summary:      &summary,
		CompleteNote: &completeNote,
	}); err != nil {
		t.Fatal(err)
	}

	done := task.TaskStatusDone
	updated, err := s.taskSvc.UpdateTask(ctx, created.ID, "scrum_master", task.UpdateTaskRequest{Status: &done})
	if err != nil {
		t.Fatal(err)
	}

	s.drainInboxRoom(roomID)

	visible := visibleInboxMessages(mustListRoomMessages(t, s.projectStudioRepo, roomID))
	if len(visible) != 1 {
		t.Fatalf("expected deterministic fallback bubble after hook failure, got %d messages: %+v", len(visible), visible)
	}
	draft := extractCustomerReplyDraft(visible[0].Content)
	if !strings.Contains(draft, "provider pembayaran sedang gangguan") {
		t.Fatalf("expected fallback Customer reply draft preserved, got %q", visible[0].Content)
	}

	// Subsequent PostTaskCompletionMessage / ensureTaskCompletionDelivered must not duplicate
	_ = s.PostTaskCompletionMessage(ctx, updated)
	detail, _ := s.taskSvc.GetTaskDetail(ctx, created.ID)
	s.ensureTaskCompletionDelivered(ctx, detail, roomID)
	if got := visibleInboxMessages(mustListRoomMessages(t, s.projectStudioRepo, roomID)); len(got) != 1 {
		t.Fatalf("expected single bubble after fallback, got %d", len(got))
	}
}

func TestCuanWorkReviewCustomerRoomUsesDraftInSinglePass(t *testing.T) {
	d := &task.TaskDetailResponse{
		Task: task.Task{
			ID:        "task_cust_single",
			ProjectID: "default",
			Summary:   "Layanan sudah normal kembali.",
		},
	}
	out := acceptedCustomerTaskResult(d, "Pemeriksaan selesai.", "Halo kak, kendala sudah teratasi dan layanan normal kembali.")
	body, draft := splitCustomerReplyDraft(out)
	if draft != "Halo kak, kendala sudah teratasi dan layanan normal kembali." {
		t.Fatalf("expected single-pass customer draft, got %q (full=%q)", draft, out)
	}
	if !strings.Contains(body, "/tasks/task_cust_single") || strings.Contains(draft, "/tasks/") {
		t.Fatalf("unexpected task link placement: body=%q draft=%q", body, draft)
	}
}

func TestInboxPostDoneTurnPromptSupersedesPreDeployReviewAfterDeployReceipt(t *testing.T) {
	ctx := context.Background()
	taskStore := task.NewMemoryStore()
	taskSvc := task.NewService(taskStore, nil)
	repo := db.NewMemoryProjectStudioRepository()

	room := &db.ProjectRoom{ID: db.GenerateUUID(), ProjectID: "proj_test", Title: "Dojo MCP", Topic: "agent-topic:dojo"}
	if err := repo.CreateRoom(ctx, room); err != nil {
		t.Fatal(err)
	}

	preDeployTime := time.Now().UTC().Add(-2 * time.Minute)
	deployTime := time.Now().UTC().Add(-1 * time.Minute)
	attemptID := "att_verify_pre_deploy"
	item := &task.Task{
		ID:                "task_stale_post_done",
		ProjectID:         "proj_test",
		SourceRoomID:      room.ID,
		Title:             "Perbaiki 404 route mcp/dojo",
		Status:            task.TaskStatusDone,
		ExecutionCategory: task.ExecutionCategoryCode,
		Instructions:      "Fix 404 route mcp/dojo",
		CommitSHA:         "753ce7f62be7fa53e21dd634f86234e5c451a4db",
		Summary:           "Source fix verified; production still returns 404 prior to deploy.",
		CompleteNote:      "Pre-deploy snapshot returned 404.",
		CreatedAt:         preDeployTime.Add(-time.Minute),
		UpdatedAt:         deployTime,
	}
	if err := taskStore.CreateTask(ctx, item); err != nil {
		t.Fatal(err)
	}
	zero := 0
	if err := taskStore.CreateAttempt(ctx, &task.TaskAttempt{
		ID:         attemptID,
		TaskID:     item.ID,
		Status:     task.AttemptStatusSucceeded,
		ExitCode:   &zero,
		CreatedAt:  preDeployTime.Add(-30 * time.Second),
		FinishedAt: &preDeployTime,
	}); err != nil {
		t.Fatal(err)
	}

	detail, err := taskSvc.GetTaskDetail(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	recordBytes, err := json.Marshal(reviewAssessmentRecord{
		RequestID:        "req_pre_deploy",
		InstructionsHash: task.LaunchInstructionsHash(item.Instructions),
		EvidenceDigest:   inboxReviewEvidenceDigest(detail),
		Assessment: inboxReviewEvaluation{
			Decision:          "revise",
			SourceReview:      "pass",
			RequestedOutcome:  "unfinished",
			RemainingWork:     "publication",
			ManagerAction:     "continue",
			ManagerReason:     "Source fix passed; waiting for production deploy.",
			Revision:          "Complete production deployment and re-check /mcp/dojo.",
			Explanation:       "Rilis hasil yang diperiksa belum tuntas.",
			Finding:           "Rilis hasil yang diperiksa belum tuntas.",
			HasActionableGaps: boolPtr(true),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := taskStore.CreateActivity(ctx, &task.TaskActivity{
		ID:           "act_pre_deploy_review",
		TaskID:       item.ID,
		AttemptID:    &attemptID,
		ActivityType: reviewAssessmentActivity,
		Author:       "coordinator",
		Message:      string(recordBytes),
		CreatedAt:    preDeployTime,
	}); err != nil {
		t.Fatal(err)
	}
	if err := taskStore.CreateActivity(ctx, &task.TaskActivity{
		ID:           task.DeploymentReceiptID(item.ID, attemptID, item.CommitSHA),
		TaskID:       item.ID,
		AttemptID:    &attemptID,
		ActivityType: "deployment_verified",
		Author:       "cuan-deploy",
		Message:      `{"health":"healthy","release_sha":"753ce7f62be7fa53e21dd634f86234e5c451a4db"}`,
		CreatedAt:    deployTime,
	}); err != nil {
		t.Fatal(err)
	}

	msgID := db.GenerateUUID()
	q := db.InboxRequest{MessageID: msgID, RoomID: room.ID}
	if err := repo.CreateMessage(ctx, &db.ProjectMessage{
		ID:         msgID,
		RoomID:     room.ID,
		AuthorType: "system",
		AuthorID:   inboxPostDoneAuthorID,
		AuthorName: "Cuan",
		Content:    "Task completed: [Perbaiki 404](" + taskWebPath(item.ProjectID, item.ID) + ").",
		CreatedAt:  deployTime.Add(time.Second),
		UpdatedAt:  deployTime.Add(time.Second),
	}); err != nil {
		t.Fatal(err)
	}

	srv := &Server{taskSvc: taskSvc, projectStudioRepo: repo}
	rawPrompt, _, handled := srv.inboxPostDoneTurnPrompt(ctx, q)
	if !handled {
		t.Fatal("expected post-done prompt to be handled")
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(rawPrompt), &payload); err != nil {
		t.Fatalf("decode prompt payload: %v", err)
	}
	if _, hasStaleReview := payload["review_assessment"]; hasStaleReview {
		t.Fatalf("expected stale pre-deploy review_assessment to be omitted after healthy deployment_verified, got %+v", payload["review_assessment"])
	}
	receipt, ok := payload["deployment_receipt"].(map[string]any)
	if !ok {
		t.Fatalf("expected deployment_receipt in post-done payload, got %#v", payload["deployment_receipt"])
	}
	if receipt["health"] != "healthy" || receipt["release_sha"] != item.CommitSHA {
		t.Fatalf("unexpected deployment_receipt: %#v", receipt)
	}
	if receipt["supersedes_pre_deploy_review"] != true || receipt["summary_predates_deploy"] != true {
		t.Fatalf("expected pre-deploy superseding flags on deployment_receipt, got %#v", receipt)
	}
	if !strings.Contains(inboxPostDoneInstruction, "MUST NOT be reported as the current live production state") {
		t.Fatal("expected post-done instruction to guard against repeating pre-deploy observations as live state")
	}
}

func boolPtr(v bool) *bool { return &v }

func mustListRoomMessages(t *testing.T, repo db.ProjectStudioRepository, roomID string) []db.ProjectMessage {
	t.Helper()
	msgs, err := repo.ListMessagesByRoomID(context.Background(), roomID)
	if err != nil {
		t.Fatal(err)
	}
	return msgs
}
