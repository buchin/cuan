package server

import (
	"github.com/buchin/cuan/internal/task"
	"strings"
	"testing"
)

func TestContinuationPresentationDoesNotChangeExecutionScope(t *testing.T) {
	technical := "First reconcile the registered project's existing release; retain exact commit receipt and do not deploy again."
	original := &inboxApprovalPlan{Title: "Langkah berikutnya", Description: technical, ProjectID: "project", Continuation: &inboxContinuationPlan{TaskID: "task", AttemptID: "attempt", Revision: technical}}
	shown := presentContinuationPlan(original)
	if shown == nil || shown.Title != "Lanjutkan pekerjaan" {
		t.Fatalf("expected visible continuation plan, got %+v", shown)
	}
	if original.Description != technical || original.Title != "Langkah berikutnya" || original.Continuation.Revision != technical {
		t.Fatal("presentation changed saved execution scope")
	}

	body := "Hasil kerja belum terverifikasi, termasuk status rilisnya.\n\nBatas perbaikan otomatis sudah tercapai; hasil sementara dan bukti tetap tersimpan.\n\n[View work](/tasks/task)"
	visible := presentContinuationText(body, original)
	if strings.Contains(visible, "status rilis") || strings.Contains(visible, "Batas perbaikan otomatis") || !strings.Contains(visible, "Bukti pemeriksaan hasil dan rilisnya belum lengkap") || !strings.Contains(visible, "/tasks/task") {
		t.Fatal("legacy technical footer leaked or result lost", visible)
	}
	if presentContinuationText(body, nil) != body {
		t.Fatal("unrelated history rewritten")
	}
	normal := &inboxApprovalPlan{Title: "Original task", Description: "Exact original acceptance scope"}
	if presentContinuationPlan(normal) != normal {
		t.Fatal("ordinary task proposal altered")
	}
}

func TestContinuationSeparatesPlainRecommendationFromBoundRevision(t *testing.T) {
	d := &task.TaskDetailResponse{Task: task.Task{ID: "task", ProjectID: "project"}, LatestAttempt: &task.TaskAttempt{ID: "attempt"}}
	decision := inboxReviewEvaluation{Decision: "revise", RemainingWork: "verification", Revision: "Run exact native verification of the existing deployed source. Do not deploy."}
	plan := parseInboxApprovalPlan(continuationPlan(d, "review-request", decision))
	if plan == nil || plan.Title != "Lanjutkan pemeriksaan" || plan.Description == decision.Revision || plan.Continuation.Revision != decision.Revision || !continuationDescriptionMatches(plan, decision) {
		t.Fatal("plain recommendation lost authoritative scope")
	}
	plan.Continuation.RemainingWork = "implementation"
	if continuationDescriptionMatches(plan, decision) {
		t.Fatal("changed visible promise accepted")
	}
}

func TestCleanStaleContinuationText(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "removes untuk melanjutkan intro with tombol di bawah",
			input: "Ringkasan hasil pekerjaan.\n\nUntuk melanjutkan perbaikan, silakan klik tombol di bawah.\nDetail tetap ada.",
			want:  "Ringkasan hasil pekerjaan.\n\nDetail tetap ada.",
		},
		{
			name:  "removes silakan konfirmasi intro with tombol di bawah",
			input: "Hasil pemeriksaan awal.\n\n  Silakan konfirmasi rencana melalui tombol di bawah ini.  \nCatatan akhir.",
			want:  "Hasil pemeriksaan awal.\n\nCatatan akhir.",
		},
		{
			name:  "removes default finding gap lead-in sentence",
			input: "Temuan utama sudah dirangkum.\n\nBerdasarkan temuan di atas, terdapat celah/langkah perbaikan yang perlu ditindaklanjuti untuk mencapai gol yang diharapkan. Berikut usulan rencana eksekusi perbaikannya:\nLangkah 1: Periksa konfigurasi.",
			want:  "Temuan utama sudah dirangkum.\n\nLangkah 1: Periksa konfigurasi.",
		},
		{
			name:  "keeps ordinary text intact",
			input: "Untuk melanjutkan diskusi besok, kita bahas prioritas kuartal ini.\nSilakan konfirmasi jadwal rapat via email.\nSemua tes berjalan lancar.",
			want:  "Untuk melanjutkan diskusi besok, kita bahas prioritas kuartal ini.\nSilakan konfirmasi jadwal rapat via email.\nSemua tes berjalan lancar.",
		},
		{
			name:  "collapses excess blank lines",
			input: "\n\nParagraf pertama.\n\n\n\nUntuk melanjutkan, tekan tombol di bawah.\n\n\n\nParagraf kedua.\n\n",
			want:  "Paragraf pertama.\n\nParagraf kedua.",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := cleanStaleContinuationText(tc.input)
			if got != tc.want {
				t.Fatalf("cleanStaleContinuationText() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestCleanStaleContinuationTextEdgeCases(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "empty string",
			input: "",
			want:  "",
		},
		{
			name:  "whitespace only",
			input: "   \n\t\n  ",
			want:  "",
		},
		{
			name:  "valid line surrounded by stale lines at start and end",
			input: "Untuk melanjutkan, silakan tekan tombol di bawah.\nBerdasarkan temuan di atas, terdapat celah/langkah perbaikan yang perlu ditindaklanjuti untuk mencapai gol yang diharapkan. Berikut usulan rencana eksekusi perbaikannya:\nBaris valid yang harus dipertahankan.\nSilakan konfirmasi melalui tombol di bawah.\nUntuk melanjutkan perbaikan, klik tombol di bawah ini.",
			want:  "Baris valid yang harus dipertahankan.",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := cleanStaleContinuationText(tc.input)
			if got != tc.want {
				t.Fatalf("cleanStaleContinuationText(%q) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}
}

func TestPresentContinuationPlanNilAndNormal(t *testing.T) {
	if got := presentContinuationPlan(nil); got != nil {
		t.Fatalf("presentContinuationPlan(nil) = %+v, want nil", got)
	}

	normal := &inboxApprovalPlan{
		Title:             "Rencana biasa",
		Description:       "Deskripsi rencana tanpa continuation",
		ProjectID:         "project-1",
		ProjectName:       "Proyek Satu",
		ExecutionCategory: "implementation",
	}
	got := presentContinuationPlan(normal)
	if got != normal {
		t.Fatalf("expected same pointer for normal plan, got %p want %p", got, normal)
	}
	if got.Title != "Rencana biasa" ||
		got.Description != "Deskripsi rencana tanpa continuation" ||
		got.ProjectID != "project-1" ||
		got.ProjectName != "Proyek Satu" ||
		got.ExecutionCategory != "implementation" ||
		got.Continuation != nil {
		t.Fatalf("normal plan fields changed: got %+v", got)
	}
}

func TestCleanStaleContinuationTextWhitespace(t *testing.T) {
	if got := cleanStaleContinuationText(""); got != "" {
		t.Fatalf("cleanStaleContinuationText(%q) = %q, want %q", "", got, "")
	}
	if got := cleanStaleContinuationText("   "); got != "" {
		t.Fatalf("cleanStaleContinuationText(%q) = %q, want %q", "   ", got, "")
	}
}
