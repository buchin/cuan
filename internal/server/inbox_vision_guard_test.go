package server

import (
	"context"
	"testing"
)

// The review turn attaches screenshot evidence, so its image guard must answer
// with the same catalog-aware predicate the failover route used. Production ran
// the opencode/subq-savant-1.4-free route (its catalog declares image input) and
// then rejected the turn from name inference alone, stranding every review.
func TestInboxTurnReadsImagesUsesDeclaredCatalogVision(t *testing.T) {
	for _, item := range []struct {
		provider string
		model    string
		want     bool
		why      string
	}{
		{"opencode", "subq-savant-1.4-free", true, "free OpenCode model declares vision in its catalog"},
		{"opencode", "", true, "an Auto route names no model; the provider decides"},
		{"opencode", "deepseek-v4-flash", false, "text-only catalog entry must still be rejected"},
	} {
		if got := inboxTurnReadsImages(context.Background(), item.provider, item.model); got != item.want {
			t.Fatalf("inboxTurnReadsImages(%q,%q)=%t want %t: %s", item.provider, item.model, got, item.want, item.why)
		}
	}
}

// A vision-route mismatch is produced by our own guard, so it is a brain
// selection problem that another route can serve. The ladder must be allowed to
// try again instead of leaving the task in review forever.
func TestReviewVisionRouteMismatchIsRecoverable(t *testing.T) {
	msg := "Model subq-savant-1.4-free does not support image input (vision). Remove image attachments or switch to a vision-capable model."
	if !isTransientReviewProviderError(msg) {
		t.Fatal("a vision-route mismatch must be recoverable by another route")
	}
	if isTransientReviewProviderError("The task produced no verification evidence.") {
		t.Fatal("a real review failure must not become retryable")
	}
}
