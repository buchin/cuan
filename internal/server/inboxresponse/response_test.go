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

func TestClaimsTaskDelegatedWithoutAction(t *testing.T) {
	if !ClaimsTaskDelegatedWithoutAction("Ane udah lempar task ini ke tim dev.") {
		t.Fatal("expected Indonesian handoff claim to match")
	}
	if !ClaimsTaskDelegatedWithoutAction("I've already delegated the task.") {
		t.Fatal("expected English handoff claim to match")
	}
	if ClaimsTaskDelegatedWithoutAction("Apakah ane perlu lempar ke tim dev?") {
		t.Fatal("question must not count as handoff claim")
	}
	if ClaimsTaskDelegatedWithoutAction("Task sudah selesai dikerjakan.") {
		t.Fatal("completion statement must not count as handoff claim")
	}
}
