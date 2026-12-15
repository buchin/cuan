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
		"Tolong   bikin task untuk cek versi Go",
		"Please fix the project terminal",
	} {
		if !isDirectProjectWork(input) {
			t.Errorf("explicit work took the analysis path: %q", input)
		}
	}
	for _, input := range []string{
		"Kenapa tidak bisa push?",
		"Apakah perlu buat task?",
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
