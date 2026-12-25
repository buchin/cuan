package server

import (
	"testing"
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
