package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

func TestSplitInboxPromptChoicesWithTypedInputs(t *testing.T) {
	t.Run("datetime-range with quick option", func(t *testing.T) {
		msg := "Pilih jadwal promo.\n```cuan-prompt\n" +
			`{"question":"Kapan promo DP mulai dan berakhir? Maksimal 72 jam.","options":[{"id":"now","label":"Mulai sekarang, 72 jam","variant":"primary"}],"input":{"type":"datetime-range","start_label":"Mulai (WIB)","end_label":"Selesai (WIB)","max_hours":72,"submit_label":"Simpan jadwal"}}` +
			"\n```"
		body, p := splitInboxPromptChoices("agent", msg)
		if body != "Pilih jadwal promo." {
			t.Fatalf("unexpected body: %q", body)
		}
		if p == nil || p.Input == nil {
			t.Fatalf("expected parsed prompt input, got %+v", p)
		}
		if p.Input.Type != "datetime-range" || p.Input.MaxHours != 72 {
			t.Fatalf("unexpected input: %+v", p.Input)
		}
		if len(p.Options) != 1 {
			t.Fatalf("expected 1 quick option, got %d", len(p.Options))
		}
	})

	t.Run("input-only password card", func(t *testing.T) {
		msg := "Masukkan sandi.\n```cuan-prompt\n" +
			`{"question":"Masukkan password sementara","input":{"type":"password","label":"Password","placeholder":"Minimal 8 karakter"}}` +
			"\n```"
		_, p := splitInboxPromptChoices("agent", msg)
		if p == nil || p.Input == nil || p.Input.Type != "password" {
			t.Fatalf("expected input-only password card, got %+v", p)
		}
	})

	t.Run("rejects unknown input type", func(t *testing.T) {
		msg := "Bad.\n```cuan-prompt\n" +
			`{"question":"Bad input","input":{"type":"file"}}` +
			"\n```"
		_, p := splitInboxPromptChoices("agent", msg)
		if p != nil {
			t.Fatalf("expected unsupported input type to be rejected, got %+v", p)
		}
	})
}

func TestFormatNextOptionsPromptFence(t *testing.T) {
	if got := formatNextOptionsPromptFence(nil, "id"); got != "" {
		t.Fatalf("expected empty fence when no options provided, got %q", got)
	}

	t.Run("indonesian options with single primary and auto stop option", func(t *testing.T) {
		opts := []InboxPromptOption{
			{ID: "clean", Label: "Bersihkan workspace lama (rekomendasi)", Variant: "primary"},
			{ID: "check", Label: "Cek ulang ukuran disk", Variant: "primary"},
			{ID: "report", Label: "Kirim ringkasan ke tim", Variant: "outline"},
			{ID: "extra", Label: "Opsi keempat harus dipangkas", Variant: "outline"},
		}
		fence := formatNextOptionsPromptFence(opts, "id")
		body, parsed := splitInboxPromptChoices("agent", "Selesai."+fence)
		if body != "Selesai." || parsed == nil {
			t.Fatalf("failed to parse next_options fence: body=%q parsed=%+v fence=%q", body, parsed, fence)
		}
		if len(parsed.Options) != 4 {
			t.Fatalf("expected 3 options + 1 stop option (no auto do_all), got %d: %+v", len(parsed.Options), parsed.Options)
		}
		if parsed.Options[0].Variant != "primary" || parsed.Options[1].Variant != "outline" {
			t.Fatalf("expected only first option to stay primary, got %+v", parsed.Options)
		}
		last := parsed.Options[len(parsed.Options)-1]
		if last.ID != nextOptionsStopID || last.Label != nextOptionsStopLabelID || last.Variant != "ghost" {
			t.Fatalf("unexpected Indonesian stop option: %+v", last)
		}
		if parsed.AllowOther {
			t.Fatal("expected AllowOther=false for next_options")
		}
	})

	t.Run("english stop option", func(t *testing.T) {
		fence := formatNextOptionsPromptFence([]InboxPromptOption{
			{ID: "verify", Label: "Verify on mobile (recommended)", Variant: "primary"},
		}, "en")
		_, parsed := splitInboxPromptChoices("agent", "Done."+fence)
		if parsed == nil || len(parsed.Options) != 2 {
			t.Fatalf("expected 1 option + 1 stop option, got %+v", parsed)
		}
		if parsed.Options[1].Label != nextOptionsStopLabelEN {
			t.Fatalf("unexpected English stop option: %+v", parsed.Options[1])
		}
	})
}

func TestPromptChoicesKeepRoomOpenAndStopResolves(t *testing.T) {
	now := time.Now().UTC()
	taskUpdatedAt := now.Add(-time.Minute)
	fence := formatNextOptionsPromptFence([]InboxPromptOption{
		{ID: "verify", Label: "Cek ulang (rekomendasi)", Variant: "primary"},
	}, "id")
	msgs := []db.ProjectMessage{
		{ID: "done-msg", RoomID: "room-1", AuthorType: "agent", Content: "Selesai." + fence, CreatedAt: now},
	}
	if !hasPostTaskFollowupActivity(msgs, taskUpdatedAt) {
		t.Fatal("expected post-task cuan-prompt message to keep room in discussion")
	}

	repo := db.NewMemoryProjectStudioRepository()
	ctx := context.Background()
	room := &db.ProjectRoom{ID: db.GenerateUUID(), ProjectID: "ops", Title: "Disk Check"}
	if err := repo.CreateRoom(ctx, room); err != nil {
		t.Fatal(err)
	}
	agentMsgID := db.GenerateUUID()
	userMsgID := db.GenerateUUID()
	if err := repo.CreateMessage(ctx, &db.ProjectMessage{
		ID: agentMsgID, RoomID: room.ID, AuthorType: "agent", Content: "Selesai." + fence, CreatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateMessage(ctx, &db.ProjectMessage{
		ID: userMsgID, RoomID: room.ID, AuthorType: "user", Content: nextOptionsStopLabelID, CreatedAt: now.Add(time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	srv := &Server{projectStudioRepo: repo}
	opt, ok := srv.inboxSelectedPromptChoiceOption(ctx, db.InboxRequest{RoomID: room.ID, MessageID: userMsgID})
	if !ok || opt.ID != nextOptionsStopID {
		t.Fatalf("expected stop_here option to be detected, got ok=%v opt=%+v", ok, opt)
	}
}

func TestSplitInboxPromptChoices_WithTrailingTaskLink(t *testing.T) {
	content := "Beres semua.\n```cuan-prompt\n{\"options\":[{\"id\":\"low_priority_fixes\",\"label\":\"Bereskan temuan prioritas rendah Dojo (rekomendasi)\",\"variant\":\"primary\"}]}\n```\n\n[Lihat rincian pekerjaan](/projects/proj_1/tasks/msg_1)"
	clean, parsed := splitInboxPromptChoices("agent", content)
	if parsed == nil || len(parsed.Options) != 1 || parsed.Options[0].ID != "low_priority_fixes" {
		t.Fatalf("expected cuan-prompt parsed before trailing task link, got parsed=%+v clean=%q", parsed, clean)
	}
	if strings.Contains(clean, "cuan-prompt") || !strings.Contains(clean, "[Lihat rincian pekerjaan](/projects/proj_1/tasks/msg_1)") {
		t.Fatalf("expected clean body preserving task link without raw fence, got %q", clean)
	}
}

func TestLatestPostReleaseNextOptionsAssessment(t *testing.T) {
	att4 := "att_4"
	att5 := "att_5"
	handoff := reviewAssessmentRecord{
		Assessment: inboxReviewEvaluation{
			Decision:         "revise",
			SourceReview:     "pass",
			RemainingWork:    "publication",
			ResponseLanguage: "id",
			NextOptions: []InboxPromptOption{
				{ID: "scroll_indicator", Label: "Periksa indikator tombol gulir (rekomendasi)", Variant: "primary"},
			},
		},
	}
	rawHandoff, err := json.Marshal(handoff)
	if err != nil {
		t.Fatal(err)
	}
	unrelated := reviewAssessmentRecord{
		Assessment: inboxReviewEvaluation{
			Decision:      "revise",
			SourceReview:  "revise",
			RemainingWork: "implementation",
			NextOptions: []InboxPromptOption{
				{ID: "stale", Label: "Stale option", Variant: "outline"},
			},
		},
	}
	rawUnrelated, err := json.Marshal(unrelated)
	if err != nil {
		t.Fatal(err)
	}

	d := &task.TaskDetailResponse{
		Task: task.Task{
			ID:                "msg_release",
			ProjectID:         "proj_1",
			Title:             "Hilangkan badge unread count",
			Summary:           "Badge dihapus dan tayang.",
			ExecutionCategory: task.ExecutionCategoryCode,
			CompleteNote:      "Perubahan telah diverifikasi aktif pada rilis live.",
		},
		LatestAttempt: &task.TaskAttempt{ID: att5},
		Activities: []*task.TaskActivity{
			{TaskID: "msg_release", AttemptID: &att4, ActivityType: reviewAssessmentActivity, Author: "coordinator", Message: string(rawHandoff)},
			{TaskID: "msg_release", AttemptID: &att4, ActivityType: reviewAssessmentActivity, Author: "coordinator", Message: string(rawUnrelated)},
		},
	}
	out := formatTaskCompletionForInboxWithOptions(d, false, false)
	if !strings.Contains(out, "Periksa indikator tombol gulir (rekomendasi)") {
		t.Fatalf("expected post-release handoff next_options in completion output, got:\n%s", out)
	}
	if strings.Contains(out, "Stale option") {
		t.Fatalf("unrelated implementation next_options must not leak into completion output:\n%s", out)
	}
	if !strings.Contains(out, nextOptionsStopLabelID) {
		t.Fatalf("expected automatic stop option in completion output:\n%s", out)
	}
}

func TestFormatNextOptionsOrStopFence_NeverLeavesDeadEnd(t *testing.T) {
	for _, tc := range []struct {
		name string
		opts []InboxPromptOption
		lang string
		want string
	}{
		{"nil options id", nil, "id", nextOptionsResolveLabelID},
		{"nil options en", nil, "en", nextOptionsResolveLabelEN},
		{"blank label dropped", []InboxPromptOption{{ID: "blank", Label: "   "}}, "id", nextOptionsResolveLabelID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fence := formatNextOptionsOrStopFence(tc.opts, tc.lang)
			_, parsed := splitInboxPromptChoices("agent", "Selesai."+fence)
			if parsed == nil || len(parsed.Options) != 1 || parsed.Options[0].ID != nextOptionsStopID || parsed.Options[0].Label != tc.want {
				t.Fatalf("expected single stop_here option %q, got parsed=%+v fence=%q", tc.want, parsed, fence)
			}
		})
	}
}

func TestFormatTaskCompletionForInbox_EmitsStopOptionWithoutAssessment(t *testing.T) {
	d := &task.TaskDetailResponse{
		Task: task.Task{
			ID:        "msg_no_assessment",
			ProjectID: "proj_1",
			Title:     "Rapikan copy",
			Summary:   "Copy sudah dirapikan.",
		},
	}
	out := formatTaskCompletionForInboxWithOptions(d, false, false)
	clean, parsed := splitInboxPromptChoices("agent", out)
	if parsed == nil || len(parsed.Options) != 1 || parsed.Options[0].ID != nextOptionsStopID {
		t.Fatalf("expected stop_here fallback in completion output, got parsed=%+v out=%q", parsed, out)
	}
	if !strings.Contains(clean, "[Lihat rincian pekerjaan](/projects/proj_1/tasks/msg_no_assessment)") {
		t.Fatalf("expected task link preserved in clean body, got %q", clean)
	}
}

func TestEscalateRecoveryBreaker_EmitsInteractiveChoices(t *testing.T) {
	ctx := context.Background()
	repo := db.NewMemoryProjectStudioRepository()
	room := &db.ProjectRoom{ID: db.GenerateUUID(), ProjectID: "proj_1", Topic: "agent:ops", Title: "Blocked task room"}
	if err := repo.CreateRoom(ctx, room); err != nil {
		t.Fatal(err)
	}
	srv := &Server{projectStudioRepo: repo}
	d := &task.TaskDetailResponse{
		Task: task.Task{
			ID:            "msg_breaker",
			ProjectID:     "proj_1",
			SourceRoomID:  room.ID,
			AssignedAgent: "agent_cuan",
		},
	}
	srv.escalateRecoveryBreaker(ctx, d, recoveryCauseUnclassified)
	msgs, err := repo.ListMessagesByRoomID(ctx, room.ID)
	if err != nil || len(msgs) != 1 {
		t.Fatalf("expected 1 breaker message, got len=%d err=%v", len(msgs), err)
	}
	clean, parsed := splitInboxPromptChoices("agent", msgs[0].Content)
	if parsed == nil || len(parsed.Options) != 2 || parsed.Options[0].ID != "retry_task" || parsed.Options[1].ID != nextOptionsStopID {
		t.Fatalf("expected retry_task + stop_here choices on breaker message, got parsed=%+v content=%q", parsed, msgs[0].Content)
	}
	if strings.Contains(clean, "cuan-prompt") {
		t.Fatalf("expected clean body without raw fence, got %q", clean)
	}
	if len(msgs[0].PromptChoices) == 0 {
		t.Fatalf("expected structured PromptChoices JSONB populated on breaker message")
	}
}

func TestSplitMessagePromptChoices_PrefersStructuredColumn(t *testing.T) {
	stored := []byte(`{"options":[{"id":"from_db","label":"Dari kolom JSONB","variant":"primary"}]}`)
	legacy := "Pesan selesai.\n```cuan-prompt\n{\"options\":[{\"id\":\"from_fence\",\"label\":\"Dari fence lama\",\"variant\":\"outline\"}]}\n```"
	clean, parsed := splitMessagePromptChoices("agent", legacy, stored)
	if parsed == nil || len(parsed.Options) != 1 || parsed.Options[0].ID != "from_db" {
		t.Fatalf("expected structured DB column to take precedence, got parsed=%+v", parsed)
	}
	if strings.Contains(clean, "cuan-prompt") {
		t.Fatalf("expected clean body without raw fence, got %q", clean)
	}

	// Empty stored column falls back cleanly to legacy fence.
	_, fallback := splitMessagePromptChoices("agent", legacy, nil)
	if fallback == nil || len(fallback.Options) != 1 || fallback.Options[0].ID != "from_fence" {
		t.Fatalf("expected legacy fence fallback when DB column empty, got %+v", fallback)
	}
}

func TestFormatNextOptionsPromptFence_DoesNotAutoInjectDoAll(t *testing.T) {
	// Multiple options may be mutually exclusive alternatives -> never auto-inject do_all.
	fence := formatNextOptionsPromptFence([]InboxPromptOption{
		{ID: "opt_1", Label: "Rapikan validasi OTP", Variant: "primary"},
		{ID: "opt_2", Label: "Tambahkan tes regresi", Variant: "outline"},
	}, "id")
	_, parsed := splitInboxPromptChoices("agent", "Selesai."+fence)
	if parsed == nil || len(parsed.Options) != 3 {
		t.Fatalf("expected 3 options (2 + stop_here, no auto do_all), got %+v", parsed)
	}
	if parsed.Options[2].ID != nextOptionsStopID {
		t.Fatalf("expected stop_here last, got %+v", parsed.Options[2])
	}

	// Single action -> no do_all.
	single := formatNextOptionsPromptFence([]InboxPromptOption{
		{ID: "opt_1", Label: "Rapikan validasi OTP", Variant: "primary"},
	}, "id")
	_, parsedSingle := splitInboxPromptChoices("agent", "Selesai."+single)
	if parsedSingle == nil || len(parsedSingle.Options) != 2 || parsedSingle.Options[1].ID != nextOptionsStopID {
		t.Fatalf("expected no do_all for single option, got %+v", parsedSingle)
	}

	// open_blocked options -> no do_all.
	blocked := formatNextOptionsPromptFence([]InboxPromptOption{
		{ID: nextOptionsOpenBlockedPrefix + "t1", Label: "Bereskan: A", Variant: "outline"},
		{ID: nextOptionsOpenBlockedPrefix + "t2", Label: "Bereskan: B", Variant: "outline"},
	}, "id")
	_, parsedBlocked := splitInboxPromptChoices("agent", "Selesai."+blocked)
	if parsedBlocked == nil || len(parsedBlocked.Options) != 3 || parsedBlocked.Options[2].ID != nextOptionsStopID {
		t.Fatalf("expected no do_all for open_blocked options, got %+v", parsedBlocked)
	}
}

func TestResolveFallbackNextOptions_BlockedBeforeBacklog(t *testing.T) {
	ctx := context.Background()
	svc := task.NewService(task.NewMemoryStore(), nil)
	srv := &Server{taskSvc: svc}

	lowTask, err := svc.CreateTask(ctx, "owner", task.CreateTaskRequest{ProjectID: "proj_fb", Title: "Minor cleanup", Priority: "low"})
	if err != nil {
		t.Fatal(err)
	}
	highTask, err := svc.CreateTask(ctx, "owner", task.CreateTaskRequest{ProjectID: "proj_fb", Title: "Fix checkout bug", Priority: "high"})
	if err != nil {
		t.Fatal(err)
	}
	// Only backlog exists -> orders high before low (no longer drops normal/low).
	opts := srv.resolveFallbackNextOptions(ctx, "proj_fb", "", "id")
	if len(opts) != 2 || opts[0].ID != nextOptionsStartBacklogPrefix+highTask.ID || opts[1].ID != nextOptionsStartBacklogPrefix+lowTask.ID {
		t.Fatalf("expected backlog options ordered high (%s) then low (%s), got %+v", highTask.ID, lowTask.ID, opts)
	}
	if opts[0].Label != "Kerjakan: Fix checkout bug" || opts[0].Title != "Fix checkout bug" {
		t.Fatalf("expected concise ID label and raw title for backlog fallback, got %+v", opts[0])
	}
	optsEN := srv.resolveFallbackNextOptions(ctx, "proj_fb", "", "en")
	if len(optsEN) != 2 || optsEN[0].Label != "Start: Fix checkout bug" {
		t.Fatalf("expected concise EN label for backlog fallback, got %+v", optsEN)
	}

	// formatTaskNextOptionsFence falls back when options are empty or stop_here-only.
	fence := srv.formatTaskNextOptionsFence(ctx, "proj_fb", "", []InboxPromptOption{{ID: nextOptionsStopID}}, "id")
	_, parsed := splitInboxPromptChoices("agent", "Selesai."+fence)
	if parsed == nil || len(parsed.Options) != 3 || parsed.Options[0].ID != nextOptionsStartBacklogPrefix+highTask.ID || parsed.Options[2].ID != nextOptionsStopID {
		t.Fatalf("expected fallback fence with high, low, stop_here, got %+v", parsed)
	}

	// formatTaskNextOptionsFence preserves explicit actionable options without replacing them.
	explicit := srv.formatTaskNextOptionsFence(ctx, "proj_fb", "", []InboxPromptOption{{ID: "custom_1", Label: "Rapikan validasi OTP", Variant: "primary"}}, "id")
	_, parsedExplicit := splitInboxPromptChoices("agent", "Selesai."+explicit)
	if parsedExplicit == nil || len(parsedExplicit.Options) != 2 || parsedExplicit.Options[0].ID != "custom_1" {
		t.Fatalf("expected explicit option preserved, got %+v", parsedExplicit)
	}

	// Add blocked task with long title -> blocked takes priority and label is concise PO copy capped at 45 runes.
	blockedTask, err := svc.CreateTask(ctx, "owner", task.CreateTaskRequest{ProjectID: "proj_fb", Title: "Phase 2: Setup, migrasi, & verifikasi non-destruktif", Priority: "normal"})
	if err != nil {
		t.Fatal(err)
	}
	blockedStatus := "blocked"
	if _, err := svc.UpdateTask(ctx, blockedTask.ID, "sys", task.UpdateTaskRequest{Status: &blockedStatus}); err != nil {
		t.Fatal(err)
	}
	opts = srv.resolveFallbackNextOptions(ctx, "proj_fb", "", "id")
	if len(opts) != 1 || opts[0].ID != nextOptionsOpenBlockedPrefix+blockedTask.ID {
		t.Fatalf("expected blocked option %s to take precedence, got %+v", blockedTask.ID, opts)
	}
	if !strings.HasPrefix(opts[0].Label, "Bereskan: ") || strings.Contains(strings.ToLower(opts[0].Label), "blocked") {
		t.Fatalf("expected PO-friendly blocked fallback label without jargon, got %q", opts[0].Label)
	}
	if opts[0].Title != "Phase 2: Setup, migrasi, & verifikasi non-destruktif" {
		t.Fatalf("expected raw task title preserved for frontend i18n, got %q", opts[0].Title)
	}
	if opts[0].Label != "Bereskan: Phase 2: Setup, migrasi, & verifikasi non-destruktif" {
		t.Fatalf("expected full untruncated blocked fallback label, got %q", opts[0].Label)
	}
	optsEN = srv.resolveFallbackNextOptions(ctx, "proj_fb", "", "en")
	if len(optsEN) != 1 || !strings.HasPrefix(optsEN[0].Label, "Unblock: ") {
		t.Fatalf("expected EN blocked fallback label, got %+v", optsEN)
	}
}

func TestNormalizeStructuredDoD_TrimsDedupesAndCaps(t *testing.T) {
	items := normalizeStructuredDoD([]string{
		"  Verify   output file exists  ",
		"",
		"Verify output file exists",
		"Kriteria selesai:",
		"All unit tests pass",
	})
	if len(items) != 2 {
		t.Fatalf("expected 2 cleaned items, got %d: %+v", len(items), items)
	}
	if items[0].Text != "Verify output file exists" || items[1].Text != "All unit tests pass" {
		t.Fatalf("unexpected cleaned items: %+v", items)
	}
}

func TestDecodeInboxApprovalMessage_PreservesStructuredDoDChecklist(t *testing.T) {
	raw := "Rencana siap.\n\n```cuan-approval\n" +
		`{"title":"Audit GC","description":"Background:\n- Disk 73% full\n- Prior audit found 52 dirs","project_id":"proj_1","execution_category":"readonly","dod_checklist":["Identify why stale locks remain","Produce concrete GC design"]}` +
		"\n```"
	_, plan := decodeInboxApprovalMessage("agent", raw)
	if plan == nil {
		t.Fatal("expected parsed approval plan")
	}
	if len(plan.DoDChecklist) != 2 || plan.DoDChecklist[0] != "Identify why stale locks remain" {
		t.Fatalf("unexpected structured dod_checklist: %+v", plan.DoDChecklist)
	}
}

func TestEnrichGenericPublicationGap_AppendsIncompleteChecklist(t *testing.T) {
	detail := &task.TaskDetailResponse{
		DoDChecklist: []task.DoDItem{
			{Text: "Build frontend lulus", Completed: true},
			{Text: "Verifikasi runtime Inbox", Completed: false},
			{Text: "Cek kontras dark mode", Completed: false},
			{Text: "Cek reload preferensi", Completed: false},
			{Text: "Item keempat tidak dipotong", Completed: false},
		},
	}

	got := enrichGenericPublicationGap(publicationGapUncontained, detail)
	if !strings.Contains(got, "Verifikasi runtime Inbox") || !strings.Contains(got, "Cek kontras dark mode") || !strings.Contains(got, "Cek reload preferensi") {
		t.Fatalf("expected up to 3 incomplete checklist items, got: %s", got)
	}
	if strings.Contains(got, "Build frontend lulus") || strings.Contains(got, "Item keempat") {
		t.Fatalf("should skip completed items and cap at 3, got: %s", got)
	}

	custom := "Bukti screenshot belum terbaca."
	if gotCustom := enrichGenericPublicationGap(custom, detail); gotCustom != custom {
		t.Fatalf("expected non-generic message untouched, got: %s", gotCustom)
	}
}

func TestPostReleaseNextOptions_FiltersRedundantRepublish(t *testing.T) {
	att4 := "att_4"
	att5 := "att_5"
	handoff := reviewAssessmentRecord{
		Assessment: inboxReviewEvaluation{
			Decision:         "revise",
			SourceReview:     "pass",
			RemainingWork:    "publication",
			ResponseLanguage: "id",
			NextOptions: []InboxPromptOption{
				{ID: "publish_prod", Label: "Publikasikan ke produksi (rekomendasi)", Variant: "primary"},
				{ID: "next_2", Label: "Rilis ulang ke produksi", Variant: "outline"},
				{ID: "next_3", Label: "Publish to production", Variant: "outline"},
				{ID: "followup_1", Label: "Rapikan copy halaman Sponsor Cuan (rekomendasi)", Variant: "outline"},
			},
		},
	}
	rawHandoff, err := json.Marshal(handoff)
	if err != nil {
		t.Fatal(err)
	}

	d := &task.TaskDetailResponse{
		Task: task.Task{
			ID:                "msg_live",
			ProjectID:         "proj_1",
			Title:             "Scroll ke pesan terbaru",
			Summary:           "Scroll sudah aktif.",
			ExecutionCategory: task.ExecutionCategoryCode,
			CompleteNote:      "Perubahan telah diverifikasi aktif pada rilis live.",
		},
		LatestAttempt: &task.TaskAttempt{ID: att5},
		Activities: []*task.TaskActivity{
			{TaskID: "msg_live", AttemptID: &att4, ActivityType: reviewAssessmentActivity, Author: "coordinator", Message: string(rawHandoff)},
		},
	}
	out := formatTaskCompletionForInboxWithOptions(d, false, false)
	for _, forbidden := range []string{"Publikasikan ke produksi", "Rilis ulang ke produksi", "Publish to production"} {
		if strings.Contains(out, forbidden) {
			t.Fatalf("post-release completion output must not offer %q:\n%s", forbidden, out)
		}
	}
	if !strings.Contains(out, "Rapikan copy halaman Sponsor Cuan (rekomendasi)") {
		t.Fatalf("expected non-publish post-release option preserved, got:\n%s", out)
	}

	// When current attempt already passed with empty NextOptions, never fall back
	// to an older pre-release publication handoff's options.
	passRec := reviewAssessmentRecord{
		InstructionsHash: task.LaunchInstructionsHash(d.Instructions),
		EvidenceDigest:   inboxReviewEvidenceDigest(d),
		Assessment: inboxReviewEvaluation{
			Decision:         "pass",
			SourceReview:     "pass",
			RemainingWork:    "none",
			Finding:          "All criteria verified.",
			Explanation:      "Perubahan sudah live.",
			ResponseLanguage: "id",
			NextOptions:      nil,
		},
	}
	rawPass, err := json.Marshal(passRec)
	if err != nil {
		t.Fatal(err)
	}
	d.Activities = append(d.Activities, &task.TaskActivity{
		TaskID:       "msg_live",
		AttemptID:    &att5,
		ActivityType: reviewAssessmentActivity,
		Author:       "coordinator",
		Message:      string(rawPass),
	})
	if got, ok := latestPostReleaseNextOptionsAssessment(d); ok {
		t.Fatalf("expected no fallback to older handoff when current pass assessment has empty NextOptions, got ok=%v %+v", ok, got)
	}

	// Board task links (start_backlog:*, open_blocked:*) are never stripped even if
	// their title happens to mention "publish".
	boardOpt := InboxPromptOption{ID: "start_backlog:task_9", Label: "Kerjakan: Publikasikan halaman bantuan"}
	if isPostReleaseRepublishOption(boardOpt) {
		t.Fatalf("board backlog option %+v must not be filtered", boardOpt)
	}
}

func TestFinalizeInboxPostDoneOutput_FiltersRepublishChoices(t *testing.T) {
	ctx := context.Background()
	repo := db.NewMemoryProjectStudioRepository()
	room := &db.ProjectRoom{ID: db.GenerateUUID(), ProjectID: "proj_1", Topic: "agent:cuan", Title: "Inbox UX"}
	if err := repo.CreateRoom(ctx, room); err != nil {
		t.Fatal(err)
	}
	srv := &Server{projectStudioRepo: repo}
	d := &task.TaskDetailResponse{
		Task: task.Task{
			ID:           "msg_post_done",
			ProjectID:    "proj_1",
			SourceRoomID: room.ID,
			Title:        "Perbaiki scroll Inbox",
			Status:       task.TaskStatusDone,
		},
	}
	raw := "Perbaikan sudah live di produksi.\n\n```cuan-prompt\n" +
		`{"options":[{"id":"republish","label":"Publikasikan ulang ke produksi","variant":"primary"}]}` +
		"\n```"
	out := srv.finalizeInboxPostDoneOutput(ctx, db.InboxRequest{RoomID: room.ID}, d, raw)
	if strings.Contains(out, "Publikasikan ulang") {
		t.Fatalf("expected republish option stripped in post-done output, got:\n%s", out)
	}
	_, parsed := splitInboxPromptChoices("agent", out)
	if parsed == nil || len(parsed.Options) != 1 || parsed.Options[0].ID != nextOptionsStopID {
		t.Fatalf("expected stop_here fallback after stripping republish option, got parsed=%+v out=%q", parsed, out)
	}
}
