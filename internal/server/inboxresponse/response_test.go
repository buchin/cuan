package inboxresponse

import "testing"

func TestStreamReplyExtractorJSONAndPlain(t *testing.T) {
	ex := NewStreamReplyExtractor()
	got := ex.Feed(`{"reply":"Halo `) + ex.Feed(`dunia\nOK","action":null}`)
	if got != "Halo dunia\nOK" || !ex.HasEmitted() {
		t.Fatalf("unexpected extracted JSON reply: %q emitted=%v", got, ex.HasEmitted())
	}
	if extra := ex.Feed(`ignored`); extra != "" {
		t.Fatalf("expected closed reply to ignore trailing chunks, got %q", extra)
	}

	plain := NewStreamReplyExtractor()
	if got := plain.Feed("Halo biasa"); got != "Halo biasa" || !plain.HasEmitted() {
		t.Fatalf("unexpected plain reply: %q emitted=%v", got, plain.HasEmitted())
	}
}
