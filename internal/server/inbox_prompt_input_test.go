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
			t.Fatalf("expected 3 options + 1 stop option, got %d: %+v", len(parsed.Options), parsed.Options)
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
