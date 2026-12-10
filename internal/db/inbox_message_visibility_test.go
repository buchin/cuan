package db

import "testing"

func TestIsHiddenFromInboxSearchClassification(t *testing.T) {
	hidden := []ProjectMessage{
		{AuthorType: "system", AuthorID: "cuan_work_review", Content: "review instructions with needle"},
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
		{AuthorType: "user", Content: "Sistem baru saja diperbarui menurut berita itu."},
		{AuthorType: "agent", Content: "Saya sedang memeriksa hasilnya."},
	}
	for _, msg := range visible {
		if IsHiddenFromInboxSearch(msg) {
			t.Fatalf("expected visible message: %+v", msg)
		}
	}
}
