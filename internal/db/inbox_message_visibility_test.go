package db

import "testing"

func TestIsHiddenFromInboxSearchClassification(t *testing.T) {
	hidden := []ProjectMessage{
		{AuthorType: "system", AuthorID: "cuan_work_review", Content: "review instructions with needle"},
		{AuthorType: "system", AuthorID: "cuan_secret_resume", Content: "Kredensial baru sudah tersimpan. Lanjutkan pekerjaan yang tadi tertahan tanpa meminta ulang nilai rahasia tersebut."},
		{AuthorType: "system", AuthorID: "cuan_auto_continue", Content: "Langkah 1/3 selesai — lanjut otomatis ke **Berikutnya**."},
		{AuthorType: "system", AuthorID: "cuan_auto_delegation", Content: "Phase 1 verified complete. Preparing Phase 2."},
		{AuthorType: "system", AuthorID: "cuan_mcp", Content: "MCP form response accepted.\n```cuan-mcp-input-receipt\n{\"message_id\":\"m1\"}\n```"},
		{AuthorType: "agent", Content: "I’m checking the latest work update for this room."},
		{AuthorType: "user", Content: "  I'm checking the latest work update please wait."},
		{AuthorType: "agent", Content: "Review the result for [task] now."},
		{AuthorType: "agent", Content: "This update is no longer current."},
		{AuthorType: "agent", Content: "Hasil perubahan sudah diperiksa secara independen. Cuan sedang menerapkannya melalui jalur rilis proyek."},
		{AuthorType: "agent", Content: PublicationGapUncontained},
		{AuthorType: "agent", Content: "Keputusan review belum tersimpan. Status dan hasil pekerjaan belum diubah."},
		{AuthorType: "agent", Content: "Files from this work session are attached."},
		{AuthorType: "agent", Content: "Pembuka.\n{\"text\":\"Files from this work session\"}"},
		{AuthorType: "system", AuthorID: "system_status", Content: "Sistem baru saja diperbarui. Banyak hal berubah."},
		{AuthorType: "system", Content: "\tPenyimpanan server sempat penuh."},
		{AuthorType: "system", Content: "Kapasitas AI sedang disesuaikan."},
		{AuthorType: "system", Content: "Pekerjaan sebelumnya sempat terhenti."},
	}
	for _, msg := range hidden {
		if !IsHiddenFromInboxSearch(msg) {
			t.Fatalf("expected hidden message: %+v", msg)
		}
	}
	visible := []ProjectMessage{
		{AuthorType: "user", AuthorID: "cuan_work_review", Content: "ordinary user text"},
		{AuthorType: "agent", Content: "Hasil perubahan sudah diperiksa secara independen. Cuan sedang menerapkannya melalui jalur rilis proyek.\n```cuan-approval\n{}"},
		{AuthorType: "agent", Content: "**Perbaikan badge** sudah selesai dan diverifikasi."},
		{AuthorType: "system", AuthorID: "cuan_assistant", Content: "Koneksi GitHub belum tersedia."},
		{AuthorType: "system", AuthorID: "cuan_secret", Content: "Kredensial tersimpan."},
		{AuthorType: "system", AuthorID: "cuan_mcp", Content: "Hasil eksternal dari tool MCP demo:\n\nOK"},
		{AuthorType: "system", AuthorID: "cuan_mcp", Content: "Hasil dari provider belum terkonfirmasi. Cuan tidak mengulangi panggilan secara otomatis."},
		{AuthorType: "user", Content: "Sistem baru saja diperbarui menurut berita itu."},
		{AuthorType: "agent", Content: "Saya sedang memeriksa hasilnya."},
	}
	for _, msg := range visible {
		if IsHiddenFromInboxSearch(msg) {
			t.Fatalf("expected visible message: %+v", msg)
		}
	}
	cond, args := visibleInboxSearchCondition(2)
	if cond == "" || len(args) == 0 {
		t.Fatalf("expected non-empty SQL condition and args, got cond=%q args=%d", cond, len(args))
	}
}
