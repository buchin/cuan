package task

import "testing"

func TestInferExecutionCategoryUsesStructuredContractsOnly(t *testing.T) {
	// Without an explicit category or machine-readable header contract, prose
	// keywords in ANY language (including "review", "audit", "read-only") must
	// never hijack a task into the readonly lane.
	for _, tt := range []struct{ title, instructions, want string }{
		{"Implementasi jalur sealed provisioning dan samakan ikon status review Inbox", "Perbaiki tampilan review di Inbox dan jangan sentuh room customer.", ExecutionCategoryCode},
		{"Audit", "Inspect the frontend component implementation; do not deploy.", ExecutionCategoryCode},
		{"Sesi Analisis Mandiri: Audit Paket cloudra.id via web_fetch", "Evaluasi kelayakan paket VPS.", ExecutionCategoryCode},
		{"Investigasi dan perbaiki kendala login", "Periksa log dan perbaiki bug.", ExecutionCategoryCode},
		{"ボタンの不具合を修正する (review)", "list all items and inspect queries.", ExecutionCategoryCode},
		{"Explicit readonly header", "Cuan managed delegation v1.\nPublication policy contract: allow_push=false allow_deploy=false read_only_repository=true\nInspect status only.", ExecutionCategoryReadOnly},
		{"Explicit writable header", "Cuan managed delegation v1.\nPublication policy contract: allow_push=true allow_deploy=false read_only_repository=false\nAudit and fix bug.", ExecutionCategoryCode},
	} {
		t.Run(tt.title, func(t *testing.T) {
			if got := InferExecutionCategory(tt.title, tt.instructions); got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestInferStandaloneDownloadDoesNotRequireCodingRepository(t *testing.T) {
	scope := "Cuan managed delegation v1.\nTujuan: Membuat dan memverifikasi berkas hasil.txt sebagai lampiran unduhan mandiri.\nPekerjaan bersifat mandiri: tidak membuat project baru, tidak mengubah repositori atau file konfigurasi, dan tidak melakukan deployment.\nUser authorization: Ini pekerjaan mandiri; tidak perlu mengubah repositori atau konfigurasi, dan jangan deploy."
	if got := InferExecutionCategory("Buat berkas hasil.txt", scope); got != ExecutionCategoryOps {
		t.Fatalf("standalone download routed to %q, want ops", got)
	}
}

func TestInferStandaloneFileWithDilarangRepositoryScope(t *testing.T) {
	scope := "Cuan managed delegation v1.\n### Problem Statement & Scope\nBuat file standalone `cleanup-workflow.md` secara mandiri di ruang artifact privat sesuai instruksi eksplisit pengguna.\n\n### Batasan & Larangan Ketat\n- Dilarang membuka atau mengubah repositori aplikasi.\n- Dilarang melakukan clone, build, tes aplikasi, browser automation, SSH, akses database, menghubungi customer, git push, atau deploy.\n- Wajib bekerja secara eksklusif di ruang artifact privat."
	if got := InferExecutionCategory("Buat dan verifikasi file cleanup-workflow.md", scope); got != ExecutionCategoryOps {
		t.Fatalf("explicit standalone scope routed to %q, want ops", got)
	}
}

func TestInferMultilingualTaskWithImplementStageAlwaysCode(t *testing.T) {
	titleES := "Corregir problema de interfaz de usuario"
	instructionsES := "Conversation:\nUser: Por favor inspeccione la vista y luego corrija el error."
	if got := InferExecutionCategoryWithStages(titleES, instructionsES, []string{"implement"}); got != ExecutionCategoryCode {
		t.Fatalf("Spanish task with implement stage got %q, want code", got)
	}

	titleJA := "ボタンの不具合を修正する"
	instructionsJA := "Conversation:\n- User: list all items and inspect queries."
	if got := InferExecutionCategoryWithStages(titleJA, instructionsJA, []string{"implement", "verify"}); got != ExecutionCategoryCode {
		t.Fatalf("Japanese task with implement stage got %q, want code", got)
	}
}
