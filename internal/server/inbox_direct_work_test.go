package server

import (
	"context"
	"testing"
	"time"
)

func TestDirectProjectWorkIntakeRouting(t *testing.T) {
	for _, input := range []string{
		"Perbaiki sesi terminal codex ga bsa akses mcp cuan dan push dev",
		"Buat dan langsung jalankan satu task read-only",
		"Bikinkan kupon diskon untuk pelanggan baru",
		"Start initial task",
		"Push dan deploy sekarang",
		"Kok izin deploy belum aktif? Push dan deploy sekarang.",
		"Create the approved report",
		"Tolong   bikin task untuk cek versi Go",
		"Gas jalankan perbaikan produksi dojo",
		"Gas, buat task baru",
		"Gas, di proyek cuan (branch dev), tolong perbaiki GET /api/v1/chat/contacts?view=list&q=cuan yang gagal",
		"Lanjutkan task msg_ac730d8a sekarang",
		"Gas, tolong lanjutkan task msg_ac730d8a sekarang",
		"Please fix the project terminal",
	} {
		if !isDirectProjectWork(input) {
			t.Errorf("explicit work took the analysis path: %q", input)
		}
	}
	for _, input := range []string{
		"Kenapa tidak bisa push?",
		"Apakah perlu buat task?",
		"Should we push and deploy now?",
		"Jangan perbaiki dulu",
		"gas",
	} {
		if isDirectProjectWork(input) {
			t.Errorf("ordinary discussion took the task intake path: %q", input)
		}
	}
	ctx := context.WithValue(context.Background(), inboxWorkRouteKey{}, true)
	if inboxPrefersFree(ctx) || inboxToolFreeBudget(ctx) != 35*time.Second {
		t.Fatal("task intake did not use work priority and its short budget")
	}
}
